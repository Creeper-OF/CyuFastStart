package worker

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"cyufaststart/internal/mp4"
)

type Result struct {
	Elapsed    time.Duration
	BeforeSize int64
	AfterSize  int64
	MoovBefore int64
	MoovAfter  int64
}

func FindFFmpeg() string {
	candidates := []string{
		"/usr/bin/ffmpeg",
		"/usr/trim/lib/mediasrv/ffmpeg",
		"/usr/local/bin/ffmpeg",
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		return p
	}
	return ""
}

// RemuxFastStart performs a lossless container remux moving moov to the beginning,
// verifies the output atom layout, preserves mtime/mode/ownership, and atomically replaces src.
func RemuxFastStart(ctx context.Context, ffmpegPath, src string, before mp4.ProbeResult) (Result, error) {
	start := time.Now()
	st, err := os.Stat(src)
	if err != nil {
		return Result{}, fmt.Errorf("stat source: %w", err)
	}
	origModTime := st.ModTime()
	origMode := st.Mode().Perm()
	var origUID, origGID int = -1, -1
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		origUID = int(sys.Uid)
		origGID = int(sys.Gid)
	}

	dir := filepath.Dir(src)
	base := filepath.Base(src)
	tmpPath := filepath.Join(dir, fmt.Sprintf(".cyufaststart_tmp_%d_%s", time.Now().UnixNano(), base))
	defer func() {
		_ = os.Remove(tmpPath)
	}()

	args := []string{
		"-nostdin", "-y", "-hide_banner", "-loglevel", "error",
		"-i", src,
		"-map", "0:v?", "-map", "0:a?", "-map", "0:s?",
		"-c", "copy",
		"-movflags", "+faststart",
		tmpPath,
	}

	var cmd *exec.Cmd
	if ionicePath, err := exec.LookPath("ionice"); err == nil {
		fullArgs := append([]string{"-c", "3", ffmpegPath}, args...)
		cmd = exec.CommandContext(ctx, ionicePath, fullArgs...)
	} else {
		cmd = exec.CommandContext(ctx, ffmpegPath, args...)
	}

	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := stderr.String()
		if len(msg) > 240 {
			msg = msg[:240]
		}
		return Result{}, fmt.Errorf("ffmpeg failed: %w (%s)", err, msg)
	}

	after, err := mp4.InspectFile(tmpPath)
	if err != nil {
		return Result{}, fmt.Errorf("verify output failed: %w", err)
	}
	if after.Status != mp4.StatusFastStart {
		return Result{}, fmt.Errorf("output verification failed: status=%s", after.Status)
	}
	if before.FileSize > 0 && after.FileSize < before.FileSize*90/100 {
		return Result{}, fmt.Errorf("output unexpectedly truncated: before=%d after=%d", before.FileSize, after.FileSize)
	}

	// Re-check that source was not modified while ffmpeg was running.
	stNow, err := os.Stat(src)
	if err != nil {
		return Result{}, fmt.Errorf("source disappeared during remux: %w", err)
	}
	if stNow.Size() != st.Size() || !stNow.ModTime().Equal(origModTime) {
		return Result{}, fmt.Errorf("source modified during remux, aborting replace for safety")
	}

	_ = os.Chmod(tmpPath, origMode)
	if origUID >= 0 && origGID >= 0 {
		_ = os.Chown(tmpPath, origUID, origGID)
	}
	_ = os.Chtimes(tmpPath, origModTime, origModTime)

	if err := os.Rename(tmpPath, src); err != nil {
		return Result{}, fmt.Errorf("atomic rename failed: %w", err)
	}
	return Result{
		Elapsed:    time.Since(start),
		BeforeSize: before.FileSize,
		AfterSize:  after.FileSize,
		MoovBefore: before.MoovOffset,
		MoovAfter:  after.MoovOffset,
	}, nil
}
