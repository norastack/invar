//go:build unix

package verifier

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

func defaultLockFilePath() string {
	return filepath.Join("/tmp", fmt.Sprintf("noraflow-go-test-%d.lock", os.Getuid()))
}

func tryFlockFile(f *os.File, exclusive bool) (bool, error) {
	how := syscall.LOCK_SH | syscall.LOCK_NB
	if exclusive {
		how = syscall.LOCK_EX | syscall.LOCK_NB
	}
	err := syscall.Flock(int(f.Fd()), how)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
		return false, nil
	}
	return false, fmt.Errorf("flock %s: %w", f.Name(), err)
}

func unlockFlockFile(f *os.File) {
	if f == nil {
		return
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}
