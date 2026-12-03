//go:build !unix

package verifier

import (
	"os"
	"path/filepath"
)

func defaultLockFilePath() string {
	return filepath.Join(os.TempDir(), "noraflow-go-test.lock")
}

func tryFlockFile(_ *os.File, _ bool) (bool, error) {
	return true, nil
}

func unlockFlockFile(_ *os.File) {}
