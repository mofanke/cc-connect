//go:build darwin || linux

package codex

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

// PrivateSessionWriterBusy checks Codex's local thread writer lock without
// opening a thread. The app-server still arbitrates the later resume.
func (a *Agent) PrivateSessionWriterBusy(id string) (bool, error) {
	threadID, err := uuid.Parse(id)
	if err != nil || threadID.String() != id {
		return false, nil
	}
	a.mu.RLock()
	codexHome, appServerURL := a.codexHome, a.appServerURL
	a.mu.RUnlock()
	if appServerURL != "" {
		return false, nil
	}

	lock := filepath.Join(resolveCodexHomeDir(codexHome), "thread-writer-locks", id+".lock")
	file, err := os.Open(lock)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("open Codex thread writer lock: %w", err)
	}
	defer file.Close()
	err = unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("check Codex thread writer lock: %w", err)
	}
	return false, nil
}
