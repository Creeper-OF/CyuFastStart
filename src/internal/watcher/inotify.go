//go:build linux

package watcher

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"unsafe"
)

const watchMask = syscall.IN_CLOSE_WRITE | syscall.IN_MOVED_TO | syscall.IN_CREATE | syscall.IN_DELETE_SELF | syscall.IN_MOVE_SELF

type ExcludeFunc func(path string, name string) bool
type EventFunc func(path string)

type watchEntry struct {
	dir       string
	recursive bool
}

type Watcher struct {
	mu       sync.Mutex
	fd       int
	wdToInfo map[int]watchEntry
	pathToWd map[string]int
	exclude  ExcludeFunc
	onFile   EventFunc
	stopCh   chan struct{}
	closed   bool
}

func New(exclude ExcludeFunc, onFile EventFunc) (*Watcher, error) {
	fd, err := syscall.InotifyInit1(syscall.IN_CLOEXEC)
	if err != nil {
		return nil, err
	}
	return &Watcher{
		fd:       fd,
		wdToInfo: make(map[int]watchEntry),
		pathToWd: make(map[string]int),
		exclude:  exclude,
		onFile:   onFile,
		stopCh:   make(chan struct{}),
	}, nil
}

func (w *Watcher) AddFolder(root string, recursive bool) int {
	if !recursive {
		if w.addDir(root, false) {
			return 1
		}
		return 0
	}
	added := 0
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if p != root && w.exclude != nil && w.exclude(p, d.Name()) {
			return filepath.SkipDir
		}
		if w.addDir(p, true) {
			added++
		}
		return nil
	})
	return added
}

func (w *Watcher) addDir(dir string, recursive bool) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return false
	}
	if wd, exists := w.pathToWd[dir]; exists {
		if recursive && !w.wdToInfo[wd].recursive {
			w.wdToInfo[wd] = watchEntry{dir: dir, recursive: true}
		}
		return false
	}
	wd, err := syscall.InotifyAddWatch(w.fd, dir, watchMask)
	if err != nil {
		return false
	}
	w.wdToInfo[wd] = watchEntry{dir: dir, recursive: recursive}
	w.pathToWd[dir] = wd
	return true
}

func (w *Watcher) WatchCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.wdToInfo)
}

func (w *Watcher) Start() {
	go w.loop()
}

func (w *Watcher) Close() {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	close(w.stopCh)
	_ = syscall.Close(w.fd)
	w.mu.Unlock()
}

func (w *Watcher) loop() {
	buf := make([]byte, 64*1024)
	evSize := int(unsafe.Sizeof(syscall.InotifyEvent{}))
	for {
		n, err := syscall.Read(w.fd, buf)
		if err != nil {
			select {
			case <-w.stopCh:
				return
			default:
				if err == syscall.EINTR {
					continue
				}
				return
			}
		}
		if n < evSize {
			continue
		}
		offset := 0
		for offset+evSize <= n {
			ev := (*syscall.InotifyEvent)(unsafe.Pointer(&buf[offset]))
			nameLen := int(ev.Len)
			var name string
			if nameLen > 0 && offset+evSize+nameLen <= n {
				raw := buf[offset+evSize : offset+evSize+nameLen]
				if idx := bytes.IndexByte(raw, 0); idx >= 0 {
					raw = raw[:idx]
				}
				name = string(raw)
			}
			offset += evSize + nameLen
			w.handleEvent(int(ev.Wd), ev.Mask, name)
		}
	}
}

func (w *Watcher) handleEvent(wd int, mask uint32, name string) {
	w.mu.Lock()
	info, ok := w.wdToInfo[wd]
	if ok && (mask&(syscall.IN_DELETE_SELF|syscall.IN_MOVE_SELF|syscall.IN_IGNORED) != 0) {
		delete(w.wdToInfo, wd)
		delete(w.pathToWd, info.dir)
		w.mu.Unlock()
		return
	}
	w.mu.Unlock()
	if !ok || name == "" {
		return
	}
	fullPath := filepath.Join(info.dir, name)
	if mask&syscall.IN_ISDIR != 0 {
		if info.recursive && mask&(syscall.IN_CREATE|syscall.IN_MOVED_TO) != 0 {
			if w.exclude == nil || !w.exclude(fullPath, name) {
				w.AddFolder(fullPath, true)
			}
		}
		return
	}
	if mask&(syscall.IN_CLOSE_WRITE|syscall.IN_MOVED_TO) != 0 {
		if st, err := os.Stat(fullPath); err == nil && !st.IsDir() {
			if w.onFile != nil {
				w.onFile(fullPath)
			}
		}
	}
}
