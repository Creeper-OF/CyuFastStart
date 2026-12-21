package api

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var volNameRe = regexp.MustCompile(`^vol[1-9][0-9]*$`)

type BrowseItem struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

func (s *Server) handleBrowse(w http.ResponseWriter, r *http.Request) {
	reqPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if reqPath == "" || reqPath == "/" {
		entries, _ := os.ReadDir("/")
		var vols []BrowseItem
		for _, e := range entries {
			if e.IsDir() && volNameRe.MatchString(e.Name()) {
				vols = append(vols, BrowseItem{Name: e.Name(), Path: "/" + e.Name()})
			}
		}
		sort.Slice(vols, func(i, j int) bool { return vols[i].Name < vols[j].Name })
		writeJSON(w, http.StatusOK, map[string]any{
			"current": "/",
			"parent":  "",
			"dirs":    vols,
		})
		return
	}

	clean := filepath.Clean(reqPath)
	if !strings.HasPrefix(clean, "/vol") {
		writeErr(w, http.StatusBadRequest, "仅支持浏览本地存储卷（/vol*）")
		return
	}
	entries, err := os.ReadDir(clean)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "无法读取目录: "+err.Error())
		return
	}

	cfg := s.store.GetConfig()
	excl := map[string]bool{}
	for _, x := range cfg.ExcludeNames {
		excl[strings.ToLower(x)] = true
	}

	var dirs []BrowseItem
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, ".") || excl[strings.ToLower(name)] {
			continue
		}
		dirs = append(dirs, BrowseItem{
			Name: name,
			Path: filepath.Join(clean, name),
		})
	}
	sort.Slice(dirs, func(i, j int) bool { return strings.ToLower(dirs[i].Name) < strings.ToLower(dirs[j].Name) })

	parent := filepath.Dir(clean)
	if parent == "/" || !strings.HasPrefix(parent, "/vol") {
		parent = "/"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"current": clean,
		"parent":  parent,
		"dirs":    dirs,
	})
}
