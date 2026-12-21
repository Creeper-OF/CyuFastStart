package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"cyufaststart/internal/guard"
	"cyufaststart/internal/mp4"
	"cyufaststart/internal/store"
	"cyufaststart/internal/worker"
)

func (m *Manager) onWatchEvent(path string) {
	cfg := m.store.GetConfig()
	if guard.IsTempOrHidden(path) || !guard.HasAllowedExt(path, cfg.Extensions) {
		return
	}
	st, err := os.Stat(path)
	if err != nil || st.IsDir() {
		return
	}
	initSize := st.Size()
	initMod := st.ModTime()
	waitDur := time.Duration(cfg.DebounceSeconds) * time.Second

	m.mu.Lock()
	if old, ok := m.pending[path]; ok {
		old.Stop()
	}
	m.pending[path] = time.AfterFunc(waitDur, func() {
		m.mu.Lock()
		delete(m.pending, path)
		running := m.running
		m.mu.Unlock()
		if !running {
			return
		}
		st2, err := os.Stat(path)
		if err != nil || st2.IsDir() {
			return
		}
		if st2.Size() != initSize || !st2.ModTime().Equal(initMod) {
			m.onWatchEvent(path)
			return
		}
		m.inspectAndQueue(path, m.store.GetConfig().Extensions, "watch")
	})
	m.mu.Unlock()
}

func (m *Manager) inspectAndQueue(path string, exts []string, source string) {
	if guard.IsTempOrHidden(path) || !guard.HasAllowedExt(path, exts) {
		return
	}
	if source == "scan" {
		m.mu.Lock()
		m.scanScanned++
		m.mu.Unlock()
	}
	res, err := mp4.InspectFile(path)
	if err != nil {
		return
	}
	switch res.Status {
	case mp4.StatusFastStart:
		m.store.RemoveBroken(path)
		m.store.UpdateStats(func(st *store.Stats) { st.TotalSkipped++ })
		return
	case mp4.StatusNoMoov:
		reason := "缺少 moov 索引头，可能下载不完整"
		if res.MissingBytes > 0 {
			reason = fmt.Sprintf("缺少 moov 索引头，视频数据截断（缺失约 %.1f MB）", float64(res.MissingBytes)/1048576)
		}
		m.store.UpsertBroken(store.BrokenItem{
			Path:         path,
			SizeBytes:    res.FileSize,
			MissingBytes: res.MissingBytes,
			Reason:       reason,
		})
		m.store.AppendLog("warn", source, fmt.Sprintf("检测到损坏/截断视频（%s）: %s", reason, filepath.Base(path)))
		m.store.AppendHistory(store.HistoryItem{
			Path: path, Action: "broken", SizeBytes: res.FileSize, Detail: reason,
		})
		return
	case mp4.StatusMoovAtEnd:
		if m.enqueue(Job{Path: path, Source: source}) {
			if source == "scan" {
				m.mu.Lock()
				m.scanQueued++
				m.mu.Unlock()
			}
			m.store.AppendLog("info", source, fmt.Sprintf("发现末尾索引视频（%.1f MB，moov@%.1fMB），已入队: %s",
				float64(res.FileSize)/1048576, float64(res.MoovOffset)/1048576, filepath.Base(path)))
		}
	}
}

func (m *Manager) enqueue(job Job) bool {
	m.mu.Lock()
	if m.inQueue[job.Path] {
		m.mu.Unlock()
		return false
	}
	m.inQueue[job.Path] = true
	m.mu.Unlock()

	select {
	case m.queueCh <- job:
		return true
	default:
		m.mu.Lock()
		delete(m.inQueue, job.Path)
		m.mu.Unlock()
		return false
	}
}

func (m *Manager) workerLoop() {
	for {
		select {
		case <-m.stopCh:
			return
		case job := <-m.queueCh:
			m.processJob(job)
		}
	}
}

func (m *Manager) processJob(job Job) {
	defer func() {
		m.mu.Lock()
		delete(m.inQueue, job.Path)
		m.currentFile = ""
		m.currentSize = 0
		m.currentSince = time.Time{}
		m.mu.Unlock()
	}()

	if m.ffmpegPath == "" {
		return
	}
	m.mu.Lock()
	running := m.running
	m.mu.Unlock()
	if !running && job.Source == "watch" {
		return
	}

	// Double-check no process is writing to this file right now.
	if open, procInfo := guard.IsOpenForWrite(job.Path); open {
		m.store.AppendLog("warn", job.Source, fmt.Sprintf("文件仍在写入中（%s），延后处理: %s", procInfo, filepath.Base(job.Path)))
		m.onWatchEvent(job.Path)
		return
	}

	probe, err := mp4.InspectFile(job.Path)
	if err != nil || probe.Status != mp4.StatusMoovAtEnd {
		return
	}

	cfg := m.store.GetConfig()
	okSpace, avail, need, err := guard.CheckFreeSpace(filepath.Dir(job.Path), probe.FileSize, cfg.MinFreeGB)
	if err == nil && !okSpace {
		msg := fmt.Sprintf("磁盘剩余空间不足（剩余 %.1f GB < 需要 %.1f GB），跳过: %s",
			float64(avail)/1073741824, float64(need)/1073741824, filepath.Base(job.Path))
		m.store.AppendLog("error", job.Source, msg)
		m.store.AppendHistory(store.HistoryItem{
			Path: job.Path, Action: "error", SizeBytes: probe.FileSize, Detail: msg,
		})
		return
	}

	m.mu.Lock()
	m.currentFile = job.Path
	m.currentSize = probe.FileSize
	m.currentSince = time.Now()
	m.mu.Unlock()

	res, err := worker.RemuxFastStart(m.ctx, m.ffmpegPath, job.Path, probe)
	if err != nil {
		m.store.UpdateStats(func(st *store.Stats) { st.TotalErrors++ })
		m.store.AppendLog("error", job.Source, fmt.Sprintf("索引前置失败: %s -> %v", filepath.Base(job.Path), err))
		m.store.AppendHistory(store.HistoryItem{
			Path: job.Path, Action: "error", SizeBytes: probe.FileSize, Detail: err.Error(),
		})
		return
	}

	m.store.RemoveBroken(job.Path)
	m.store.UpdateStats(func(st *store.Stats) { st.TotalFixed++ })
	m.store.AppendLog("ok", job.Source, fmt.Sprintf("已完成索引前置（耗时 %.1fs，%.1f MB，moov %.1fMB -> %.2fMB）: %s",
		res.Elapsed.Seconds(), float64(res.AfterSize)/1048576,
		float64(res.MoovBefore)/1048576, float64(res.MoovAfter)/1048576, filepath.Base(job.Path)))
	m.store.AppendHistory(store.HistoryItem{
		Path:       job.Path,
		Action:     "fixed",
		SizeBytes:  res.AfterSize,
		ElapsedMs:  res.Elapsed.Milliseconds(),
		MoovBefore: res.MoovBefore,
		Detail:     fmt.Sprintf("moov %.1fMB -> %.2fMB（无损替换）", float64(res.MoovBefore)/1048576, float64(res.MoovAfter)/1048576),
	})
}
