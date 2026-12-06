package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type homeLock struct {
	file *os.File
	path string
}

// acquireHomeLock obtains an exclusive non-blocking OS lock on <home>/daemon.lock
// and records the current PID in the lock file. If another daemon already holds
// the lock, it returns an error containing "lock" and the holder PID without
// modifying daemon.lock or daemon.json.
func acquireHomeLock(homeDir string) (*homeLock, error) {
	if err := os.MkdirAll(homeDir, 0o755); err != nil {
		return nil, fmt.Errorf("daemon: create home directory for lock: %w", err)
	}
	lockPath := filepath.Join(homeDir, "daemon.lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("daemon: open home lock %s: %w", lockPath, err)
	}
	acquired, err := tryFlockExclusive(f)
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("daemon: lock %s: %w", lockPath, err)
	}
	if !acquired {
		holder := readLockHolderPID(homeDir, lockPath)
		_ = f.Close()
		if holder != "" {
			return nil, fmt.Errorf("daemon: home %s is already locked by pid %s (%s)", homeDir, holder, lockPath)
		}
		return nil, fmt.Errorf("daemon: home %s is already locked (%s)", homeDir, lockPath)
	}

	if err := f.Truncate(0); err != nil {
		_ = unlockFile(f)
		_ = f.Close()
		return nil, fmt.Errorf("daemon: truncate lock file: %w", err)
	}
	if _, err := f.Seek(0, 0); err != nil {
		_ = unlockFile(f)
		_ = f.Close()
		return nil, fmt.Errorf("daemon: seek lock file: %w", err)
	}
	if _, err := fmt.Fprintf(f, "%d\n", os.Getpid()); err != nil {
		_ = unlockFile(f)
		_ = f.Close()
		return nil, fmt.Errorf("daemon: write lock pid: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = unlockFile(f)
		_ = f.Close()
		return nil, fmt.Errorf("daemon: sync lock file: %w", err)
	}
	return &homeLock{file: f, path: lockPath}, nil
}

func (l *homeLock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	f := l.file
	l.file = nil
	unlockErr := unlockFile(f)
	closeErr := f.Close()
	if unlockErr != nil {
		return unlockErr
	}
	return closeErr
}

func readLockHolderPID(homeDir, lockPath string) string {
	for attempt := 0; attempt < 3; attempt++ {
		if data, err := os.ReadFile(lockPath); err == nil {
			if pid := strings.TrimSpace(string(data)); pid != "" {
				return pid
			}
		}
		if data, err := os.ReadFile(filepath.Join(homeDir, "daemon.json")); err == nil {
			var meta struct {
				PID int `json:"pid"`
			}
			if json.Unmarshal(data, &meta) == nil && meta.PID > 0 {
				return fmt.Sprintf("%d", meta.PID)
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	return ""
}
