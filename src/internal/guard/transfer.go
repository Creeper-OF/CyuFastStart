package guard

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

var ignoredTempSuffixes = []string{
	".part", ".crdownload", ".downloading", ".tmp", ".temp",
	".!qb", ".tdownload", ".aria2", ".filepart", ".xltd", ".td",
}

// IsTempOrHidden returns true for partial downloads, hidden files, or our own temp files.
func IsTempOrHidden(path string) bool {
	base := filepath.Base(path)
	if base == "" || strings.HasPrefix(base, ".") {
		return true
	}
	low := strings.ToLower(base)
	for _, suf := range ignoredTempSuffixes {
		if strings.HasSuffix(low, suf) {
			return true
		}
	}
	return false
}

// HasAllowedExt checks whether the file extension matches configured extensions (e.g. .mp4,.mov,.m4v).
func HasAllowedExt(path string, exts []string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	if ext == "" {
		return false
	}
	for _, e := range exts {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" {
			continue
		}
		if !strings.HasPrefix(e, ".") {
			e = "." + e
		}
		if ext == e {
			return true
		}
	}
	return false
}

// IsOpenForWrite scans /proc/<pid>/fd and fdinfo on Linux to detect if any process has path open for writing.
func IsOpenForWrite(targetPath string) (bool, string) {
	cleanTarget, err := filepath.EvalSymlinks(targetPath)
	if err != nil {
		cleanTarget = filepath.Clean(targetPath)
	}
	selfPID := os.Getpid()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false, ""
	}
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(ent.Name())
		if err != nil || pid == selfPID {
			continue
		}
		fdDir := filepath.Join("/proc", ent.Name(), "fd")
		fds, err := os.ReadDir(fdDir)
		if err != nil {
			continue
		}
		for _, fd := range fds {
			link, err := os.Readlink(filepath.Join(fdDir, fd.Name()))
			if err != nil || link != cleanTarget {
				continue
			}
			if fdHasWriteFlag(ent.Name(), fd.Name()) {
				comm, _ := os.ReadFile(filepath.Join("/proc", ent.Name(), "comm"))
				return true, fmt.Sprintf("pid=%d(%s)", pid, strings.TrimSpace(string(comm)))
			}
		}
	}
	return false, ""
}

func fdHasWriteFlag(pidStr, fdStr string) bool {
	data, err := os.ReadFile(filepath.Join("/proc", pidStr, "fdinfo", fdStr))
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "flags:") {
			valStr := strings.TrimSpace(strings.TrimPrefix(line, "flags:"))
			flags, err := strconv.ParseUint(valStr, 8, 64)
			if err != nil {
				return false
			}
			accMode := flags & syscall.O_ACCMODE
			return accMode == syscall.O_WRONLY || accMode == syscall.O_RDWR
		}
	}
	return false
}

// CheckFreeSpace ensures the filesystem containing dir has at least needBytes free.
func CheckFreeSpace(dir string, fileSize int64, minFreeGB int64) (ok bool, avail int64, need int64, err error) {
	var st syscall.Statfs_t
	if err = syscall.Statfs(dir, &st); err != nil {
		return false, 0, 0, err
	}
	avail = int64(st.Bavail) * int64(st.Bsize)
	if minFreeGB < 1 {
		minFreeGB = 5
	}
	need = fileSize + (fileSize / 5) + minFreeGB*1024*1024*1024
	return avail >= need, avail, need, nil
}
