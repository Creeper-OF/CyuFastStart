package engine

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"cyufaststart/internal/store"
	"cyufaststart/internal/watcher"
	"cyufaststart/internal/worker"
)

type Job struct {
	Path   string
	Source string // watch | scan
}

type StatusSnapshot struct {
	ServiceRunning bool   `json:"service_running"`
	WatcherActive  bool   `json:"watcher_active"`
	WatchedDirs    int    `json:"watched_dirs"`
	FFmpegPath     string `json:"ffmpeg_path"`
	Scanning       bool   `json:"scanning"`
	ScanScanned    int    `json:"scan_scanned"`
	ScanQueued     int    `json:"scan_queued"`
	QueueLen       int    `json:"queue_len"`
	PendingCount   int    `json:"pending_count"`
	CurrentFile    string `json:"current_file"`
	CurrentSize    int64  `json:"current_size"`
	CurrentSince   string      `json:"current_since"`
	FolderCount    int         `json:"folder_count"`
	BrokenCount    int         `json:"broken_count"`
	Stats          store.Stats `json:"stats"`
}

type Manager struct {
	store      *store.Store
	ffmpegPath string

	mu           sync.Mutex
	w            *watcher.Watcher
	running      bool
	scanning     bool
	scanCancel   context.CancelFunc
	scanScanned  int
	scanQueued   int
	currentFile  string
	currentSize  int64
	currentSince time.Time

	pending   map[string]*time.Timer
	inQueue   map[string]bool
	queueCh   chan Job
	stopCh    chan struct{}
	ctx       context.Context
	cancelAll context.CancelFunc
}

func NewManager(st *store.Store) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{
		store:      st,
		ffmpegPath: worker.FindFFmpeg(),
		pending:    make(map[string]*time.Timer),
		inQueue:    make(map[string]bool),
		queueCh:    make(chan Job, 4096),
		stopCh:     make(chan struct{}),
		ctx:        ctx,
		cancelAll:  cancel,
	}
}

func (m *Manager) Start() {
	go m.workerLoop()
	cfg := m.store.GetConfig()
	if m.ffmpegPath == "" {
		m.store.AppendLog("error", "system", "未检测到 ffmpeg，无法执行无损索引前置")
	}
	if cfg.ServiceRunning {
		m.EnableService()
	} else {
		m.store.AppendLog("info", "system", "服务已就绪（当前为暂停状态，可在面板点击启动）")
	}
}

func (m *Manager) Stop() {
	m.DisableService()
	m.cancelAll()
	close(m.stopCh)
}

func (m *Manager) EnableService() {
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return
	}
	m.running = true
	m.mu.Unlock()

	cfg := m.store.GetConfig()
	if !cfg.ServiceRunning {
		cfg.ServiceRunning = true
		_ = m.store.SaveConfig(cfg)
	}
	m.rebuildWatcher()
	m.store.AppendLog("ok", "system", fmt.Sprintf("秒播守护已启动（已托管 %d 个文件夹）", len(cfg.Folders)))
}

func (m *Manager) DisableService() {
	m.StopScan()
	m.mu.Lock()
	m.running = false
	if m.w != nil {
		m.w.Close()
		m.w = nil
	}
	for k, t := range m.pending {
		t.Stop()
		delete(m.pending, k)
	}
	m.mu.Unlock()

	cfg := m.store.GetConfig()
	if cfg.ServiceRunning {
		cfg.ServiceRunning = false
		_ = m.store.SaveConfig(cfg)
	}
	m.store.AppendLog("info", "system", "秒播守护已暂停")
}

func (m *Manager) isExcluded(p, name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	cfg := m.store.GetConfig()
	for _, ex := range cfg.ExcludeNames {
		if strings.EqualFold(name, ex) {
			return true
		}
	}
	return false
}

func (m *Manager) rebuildWatcher() {
	m.mu.Lock()
	if !m.running {
		m.mu.Unlock()
		return
	}
	if m.w != nil {
		m.w.Close()
		m.w = nil
	}
	m.mu.Unlock()

	w, err := watcher.New(m.isExcluded, m.onWatchEvent)
	if err != nil {
		m.store.AppendLog("error", "watch", fmt.Sprintf("初始化 inotify 监听失败: %v", err))
		return
	}
	cfg := m.store.GetConfig()
	totalDirs := 0
	for _, f := range cfg.Folders {
		if st, err := os.Stat(f.Path); err == nil && st.IsDir() {
			totalDirs += w.AddFolder(f.Path, f.Recursive)
		}
	}
	w.Start()
	m.mu.Lock()
	if m.running {
		m.w = w
	} else {
		w.Close()
	}
	m.mu.Unlock()
	if totalDirs > 0 {
		m.store.AppendLog("info", "watch", fmt.Sprintf("实时监听已挂载 %d 个目录（0 CPU 休眠待命）", totalDirs))
	}
}

func (m *Manager) ReloadFolders(scanPath string, recursive bool) {
	m.rebuildWatcher()
	if scanPath != "" {
		m.StartScanFolder(store.WatchFolder{Path: scanPath, Recursive: recursive})
	}
}

func (m *Manager) StartScanAll() bool {
	cfg := m.store.GetConfig()
	if len(cfg.Folders) == 0 {
		m.store.AppendLog("warn", "scan", "尚未添加任何监控文件夹，请先添加文件夹")
		return false
	}
	return m.startScan(cfg.Folders, "全部托管文件夹")
}

func (m *Manager) StartScanFolder(folder store.WatchFolder) bool {
	return m.startScan([]store.WatchFolder{folder}, folder.Path)
}

func (m *Manager) startScan(folders []store.WatchFolder, label string) bool {
	m.mu.Lock()
	if m.scanning {
		m.mu.Unlock()
		return false
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.scanning = true
	m.scanCancel = cancel
	m.scanScanned = 0
	m.scanQueued = 0
	m.mu.Unlock()

	m.store.AppendLog("info", "scan", fmt.Sprintf("开始扫描：%s", label))
	go func() {
		defer func() {
			m.mu.Lock()
			m.scanning = false
			m.scanCancel = nil
			scanned, queued := m.scanScanned, m.scanQueued
			m.mu.Unlock()
			m.store.UpdateStats(func(st *store.Stats) {
				st.LastScanAt = time.Now().Format("2006-01-02 15:04:05")
			})
			m.store.AppendLog("ok", "scan", fmt.Sprintf("扫描完成（%s）：检查 %d 个视频，发现 %d 个待前置索引", label, scanned, queued))
		}()

		cfg := m.store.GetConfig()
		for _, f := range folders {
			if ctx.Err() != nil {
				return
			}
			m.walkFolder(ctx, f, cfg.Extensions)
		}
	}()
	return true
}

func (m *Manager) StopScan() {
	m.mu.Lock()
	cancel := m.scanCancel
	m.mu.Unlock()
	if cancel != nil {
		cancel()
		m.store.AppendLog("warn", "scan", "已手动停止当前扫描")
	}
}

func (m *Manager) walkFolder(ctx context.Context, folder store.WatchFolder, exts []string) {
	if !folder.Recursive {
		entries, err := os.ReadDir(folder.Path)
		if err != nil {
			return
		}
		for _, e := range entries {
			if ctx.Err() != nil {
				return
			}
			if e.IsDir() {
				continue
			}
			m.inspectAndQueue(filepath.Join(folder.Path, e.Name()), exts, "scan")
		}
		return
	}

	_ = filepath.WalkDir(folder.Path, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return filepath.SkipAll
		}
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != folder.Path && m.isExcluded(p, d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		m.inspectAndQueue(p, exts, "scan")
		return nil
	})
}

func (m *Manager) Status() StatusSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	watched := 0
	if m.w != nil {
		watched = m.w.WatchCount()
	}
	since := ""
	if !m.currentSince.IsZero() {
		since = m.currentSince.Format("15:04:05")
	}
	cfg := m.store.GetConfig()
	brokenCnt := len(m.store.GetBroken())
	return StatusSnapshot{
		ServiceRunning: m.running,
		WatcherActive:  m.w != nil,
		WatchedDirs:    watched,
		FFmpegPath:     m.ffmpegPath,
		Scanning:       m.scanning,
		ScanScanned:    m.scanScanned,
		ScanQueued:     m.scanQueued,
		QueueLen:       len(m.queueCh),
		PendingCount:   len(m.pending),
		CurrentFile:    m.currentFile,
		CurrentSize:    m.currentSize,
		CurrentSince:   since,
		FolderCount:    len(cfg.Folders),
		BrokenCount:    brokenCnt,
		Stats:          m.store.GetStats(),
	}
}
