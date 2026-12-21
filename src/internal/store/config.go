package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type WatchFolder struct {
	ID        string `json:"id"`
	Path      string `json:"path"`
	Recursive bool   `json:"recursive"`
	AddedAt   string `json:"added_at"`
}

type Config struct {
	Folders         []WatchFolder `json:"folders"`
	ExcludeNames    []string      `json:"exclude_names"`
	Extensions      []string      `json:"extensions"`
	DebounceSeconds int           `json:"debounce_seconds"`
	MinFreeGB       int64         `json:"min_free_gb"`
	ServiceRunning  bool          `json:"service_running"`
}

type HistoryItem struct {
	Time       string `json:"time"`
	Path       string `json:"path"`
	Action     string `json:"action"` // fixed | broken | error
	SizeBytes  int64  `json:"size_bytes"`
	ElapsedMs  int64  `json:"elapsed_ms"`
	MoovBefore int64  `json:"moov_before"`
	Detail     string `json:"detail"`
}

type LogEntry struct {
	Time    string `json:"time"`
	Level   string `json:"level"` // info | ok | warn | error
	Source  string `json:"source"`
	Message string `json:"message"`
}

type Stats struct {
	LastScanAt   string `json:"last_scan_at"`
	TotalFixed   int64  `json:"total_fixed"`
	TotalSkipped int64  `json:"total_skipped"`
	TotalBroken  int64  `json:"total_broken"`
	TotalErrors  int64  `json:"total_errors"`
}

func DefaultExcludeNames() []string {
	return []string{
		"@appcenter", "@appdata", "@appconf", "@apphome",
		"@appmeta", "@appshare", "@apptemp", "appcenter-downloads",
		"mediasrv.transcode", "thumb", "docker", "@team",
		".@#local", "@eaDir", "#recycle", ".Trash-1000", "lost+found",
	}
}

func DefaultConfig() Config {
	return Config{
		Folders:         []WatchFolder{},
		ExcludeNames:    DefaultExcludeNames(),
		Extensions:      []string{".mp4", ".mov", ".m4v"},
		DebounceSeconds: 15,
		MinFreeGB:       5,
		ServiceRunning:  true,
	}
}

type Store struct {
	mu      sync.RWMutex
	dir     string
	cfg     Config
	stats   Stats
	history []HistoryItem
	logs    []LogEntry
	broken  []BrokenItem
}

func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, cfg: DefaultConfig()}
	_ = s.loadJSON("config.json", &s.cfg)
	if len(s.cfg.Extensions) == 0 {
		s.cfg.Extensions = []string{".mp4", ".mov", ".m4v"}
	}
	if len(s.cfg.ExcludeNames) == 0 {
		s.cfg.ExcludeNames = DefaultExcludeNames()
	}
	if s.cfg.DebounceSeconds < 3 {
		s.cfg.DebounceSeconds = 15
	}
	if s.cfg.MinFreeGB < 1 {
		s.cfg.MinFreeGB = 5
	}
	_ = s.loadJSON("stats.json", &s.stats)
	_ = s.loadJSON("history.json", &s.history)
	_ = s.loadJSON("logs.json", &s.logs)
	_ = s.loadJSON("broken.json", &s.broken)
	_ = s.saveJSON("config.json", s.cfg)
	return s, nil
}

func (s *Store) loadJSON(name string, dst any) error {
	b, err := os.ReadFile(filepath.Join(s.dir, name))
	if err != nil {
		return err
	}
	return json.Unmarshal(b, dst)
}

func (s *Store) saveJSON(name string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(s.dir, name+".tmp")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(s.dir, name))
}

func (s *Store) GetConfig() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c := s.cfg
	c.Folders = append([]WatchFolder(nil), s.cfg.Folders...)
	c.ExcludeNames = append([]string(nil), s.cfg.ExcludeNames...)
	c.Extensions = append([]string(nil), s.cfg.Extensions...)
	return c
}

func (s *Store) SaveConfig(c Config) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.DebounceSeconds < 3 {
		c.DebounceSeconds = 3
	}
	if c.MinFreeGB < 1 {
		c.MinFreeGB = 1
	}
	if len(c.Extensions) == 0 {
		c.Extensions = []string{".mp4", ".mov", ".m4v"}
	}
	c.ExcludeNames = cleanList(c.ExcludeNames)
	c.Extensions = cleanList(c.Extensions)
	s.cfg = c
	return s.saveJSON("config.json", s.cfg)
}

func cleanList(in []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, x := range in {
		x = strings.TrimSpace(x)
		if x != "" && !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

func (s *Store) GetStats() Stats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.stats
}

func (s *Store) UpdateStats(fn func(*Stats)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.stats)
	_ = s.saveJSON("stats.json", s.stats)
}

func (s *Store) AppendLog(level, source, msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := LogEntry{
		Time:    time.Now().Format("2006-01-02 15:04:05"),
		Level:   level,
		Source:  source,
		Message: msg,
	}
	s.logs = append(s.logs, entry)
	if len(s.logs) > 400 {
		s.logs = s.logs[len(s.logs)-400:]
	}
	_ = s.saveJSON("logs.json", s.logs)
}

func (s *Store) GetLogs(level string, limit int) []LogEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 || limit > 400 {
		limit = 200
	}
	out := make([]LogEntry, 0, limit)
	for i := len(s.logs) - 1; i >= 0 && len(out) < limit; i-- {
		if level != "" && level != "all" && s.logs[i].Level != level {
			continue
		}
		out = append(out, s.logs[i])
	}
	return out
}

func (s *Store) AppendHistory(item HistoryItem) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if item.Time == "" {
		item.Time = time.Now().Format("2006-01-02 15:04:05")
	}
	s.history = append([]HistoryItem{item}, s.history...)
	if len(s.history) > 300 {
		s.history = s.history[:300]
	}
	_ = s.saveJSON("history.json", s.history)
}

func (s *Store) GetHistory(action string, limit int) []HistoryItem {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 || limit > 300 {
		limit = 150
	}
	out := make([]HistoryItem, 0, limit)
	for _, it := range s.history {
		if action != "" && action != "all" && it.Action != action {
			continue
		}
		out = append(out, it)
		if len(out) >= limit {
			break
		}
	}
	return out
}
