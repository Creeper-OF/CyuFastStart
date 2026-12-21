package store

import (
	"os"
	"time"
)

type BrokenItem struct {
	Path         string `json:"path"`
	SizeBytes    int64  `json:"size_bytes"`
	MissingBytes int64  `json:"missing_bytes"`
	DetectedAt   string `json:"detected_at"`
	Reason       string `json:"reason"`
}

func (s *Store) UpsertBroken(item BrokenItem) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if item.DetectedAt == "" {
		item.DetectedAt = time.Now().Format("2006-01-02 15:04:05")
	}
	for i := range s.broken {
		if s.broken[i].Path == item.Path {
			s.broken[i] = item
			_ = s.saveJSON("broken.json", s.broken)
			return
		}
	}
	s.broken = append([]BrokenItem{item}, s.broken...)
	_ = s.saveJSON("broken.json", s.broken)
}

func (s *Store) RemoveBroken(path string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.broken {
		if s.broken[i].Path == path {
			s.broken = append(s.broken[:i], s.broken[i+1:]...)
			_ = s.saveJSON("broken.json", s.broken)
			return true
		}
	}
	return false
}

// GetBroken prunes any entries whose files no longer exist on disk so deleted files immediately zero out.
func (s *Store) GetBroken() []BrokenItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	alive := make([]BrokenItem, 0, len(s.broken))
	changed := false
	for _, it := range s.broken {
		if st, err := os.Stat(it.Path); err == nil && !st.IsDir() {
			alive = append(alive, it)
		} else {
			changed = true
		}
	}
	if changed {
		s.broken = alive
		_ = s.saveJSON("broken.json", s.broken)
	}
	out := make([]BrokenItem, len(s.broken))
	copy(out, s.broken)
	return out
}

func (s *Store) ClearHistory() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.history = []HistoryItem{}
	_ = s.saveJSON("history.json", s.history)
}
