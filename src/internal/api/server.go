package api

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"cyufaststart/internal/engine"
	"cyufaststart/internal/store"
)

const AppVersion = "v1.1.2"

type Server struct {
	store    *store.Store
	mgr      *engine.Manager
	staticFS fs.FS
}

func NewServer(st *store.Store, mgr *engine.Manager, staticFS fs.FS) *Server {
	return &Server{store: st, mgr: mgr, staticFS: staticFS}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/status", s.handleStatus)
	mux.HandleFunc("/api/service/start", s.handleServiceStart)
	mux.HandleFunc("/api/service/stop", s.handleServiceStop)
	mux.HandleFunc("/api/scan/all", s.handleScanAll)
	mux.HandleFunc("/api/scan/stop", s.handleScanStop)
	mux.HandleFunc("/api/folders", s.handleFolders)
	mux.HandleFunc("/api/folders/", s.handleFolderByID)
	mux.HandleFunc("/api/fs/browse", s.handleBrowse)
	mux.HandleFunc("/api/logs", s.handleLogs)
	mux.HandleFunc("/api/history", s.handleHistory)
	mux.HandleFunc("/api/history/clear", s.handleHistoryClear)
	mux.HandleFunc("/api/broken", s.handleBroken)
	mux.HandleFunc("/api/config", s.handleConfig)
	mux.Handle("/", http.FileServer(http.FS(s.staticFS)))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "/app/cyufaststart" {
			http.Redirect(w, r, "/app/cyufaststart/", http.StatusTemporaryRedirect)
			return
		}
		if strings.HasPrefix(p, "/app/cyufaststart/") {
			r2 := r.Clone(r.Context())
			r2.URL.Path = strings.TrimPrefix(p, "/app/cyufaststart")
			if r2.URL.Path == "" {
				r2.URL.Path = "/"
			}
			mux.ServeHTTP(w, r2)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func genID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"version": AppVersion,
		"status":  s.mgr.Status(),
	})
}

func (s *Server) handleServiceStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	s.mgr.EnableService()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": s.mgr.Status()})
}

func (s *Server) handleServiceStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	s.mgr.DisableService()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": s.mgr.Status()})
}

func (s *Server) handleScanAll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	started := s.mgr.StartScanAll()
	writeJSON(w, http.StatusOK, map[string]any{"ok": started})
}

func (s *Server) handleScanStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	s.mgr.StopScan()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleFolders(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"folders": s.store.GetConfig().Folders})
	case http.MethodPost:
		var req struct {
			Path      string `json:"path"`
			Recursive bool   `json:"recursive"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "无效的请求体")
			return
		}
		cleanPath := filepath.Clean(strings.TrimSpace(req.Path))
		if cleanPath == "" || cleanPath == "." || cleanPath == "/" {
			writeErr(w, http.StatusBadRequest, "请选择具体的数据目录，禁止直接选择根目录")
			return
		}
		st, err := os.Stat(cleanPath)
		if err != nil || !st.IsDir() {
			writeErr(w, http.StatusBadRequest, "所选路径不存在或不是文件夹")
			return
		}
		cfg := s.store.GetConfig()
		for _, f := range cfg.Folders {
			if filepath.Clean(f.Path) == cleanPath {
				writeErr(w, http.StatusConflict, "该文件夹已在监控列表中")
				return
			}
		}
		nf := store.WatchFolder{
			ID:        genID(),
			Path:      cleanPath,
			Recursive: req.Recursive,
			AddedAt:   time.Now().Format("2006-01-02 15:04:05"),
		}
		cfg.Folders = append(cfg.Folders, nf)
		if err := s.store.SaveConfig(cfg); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.store.AppendLog("ok", "folder", "已添加监控文件夹: "+cleanPath)
		s.mgr.ReloadFolders(cleanPath, req.Recursive)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "folder": nf})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleFolderByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/folders/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		writeErr(w, http.StatusBadRequest, "missing folder id")
		return
	}
	id := parts[0]
	cfg := s.store.GetConfig()
	idx := -1
	for i, f := range cfg.Folders {
		if f.ID == id {
			idx = i
			break
		}
	}
	if idx == -1 {
		writeErr(w, http.StatusNotFound, "文件夹不存在")
		return
	}
	if len(parts) == 2 && parts[1] == "scan" && r.Method == http.MethodPost {
		started := s.mgr.StartScanFolder(cfg.Folders[idx])
		writeJSON(w, http.StatusOK, map[string]any{"ok": started})
		return
	}
	if r.Method == http.MethodDelete {
		removed := cfg.Folders[idx]
		cfg.Folders = append(cfg.Folders[:idx], cfg.Folders[idx+1:]...)
		_ = s.store.SaveConfig(cfg)
		s.store.AppendLog("info", "folder", "已移除监控文件夹: "+removed.Path)
		s.mgr.ReloadFolders("", false)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	level := r.URL.Query().Get("level")
	writeJSON(w, http.StatusOK, map[string]any{"logs": s.store.GetLogs(level, 200)})
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	action := r.URL.Query().Get("action")
	writeJSON(w, http.StatusOK, map[string]any{"items": s.store.GetHistory(action, 150)})
}

func (s *Server) handleHistoryClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	s.store.ClearHistory()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleBroken(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"items": s.store.GetBroken()})
	case http.MethodDelete:
		var req struct {
			Path string `json:"path"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Path) == "" {
			writeErr(w, http.StatusBadRequest, "缺少文件路径")
			return
		}
		target := filepath.Clean(req.Path)
		found := false
		for _, it := range s.store.GetBroken() {
			if filepath.Clean(it.Path) == target {
				found = true
				break
			}
		}
		if !found {
			writeErr(w, http.StatusNotFound, "该文件不在当前损坏列表中")
			return
		}
		if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
			writeErr(w, http.StatusInternalServerError, "删除失败: "+err.Error())
			return
		}
		s.store.RemoveBroken(target)
		s.store.AppendLog("info", "broken", "已手动删除损坏视频: "+filepath.Base(target))
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.store.GetConfig())
	case http.MethodPost:
		var req struct {
			DebounceSeconds int      `json:"debounce_seconds"`
			MinFreeGB       int64    `json:"min_free_gb"`
			Extensions      []string `json:"extensions"`
			ExcludeNames    []string `json:"exclude_names"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "无效的配置格式")
			return
		}
		cfg := s.store.GetConfig()
		cfg.DebounceSeconds = req.DebounceSeconds
		cfg.MinFreeGB = req.MinFreeGB
		cfg.Extensions = req.Extensions
		cfg.ExcludeNames = req.ExcludeNames
		if err := s.store.SaveConfig(cfg); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.store.AppendLog("ok", "config", "参数设置已保存")
		s.mgr.ReloadFolders("", false)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": s.store.GetConfig()})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}
