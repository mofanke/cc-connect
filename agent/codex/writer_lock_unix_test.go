//go:build darwin || linux

package codex

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

func TestPrivateSessionWriterBusy_ReportsOccupiedAndReleasedThread(t *testing.T) {
	home := t.TempDir()
	id := uuid.NewString()
	agent := &Agent{codexHome: home}
	dir := filepath.Join(home, "thread-writer-locks")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	writer, err := os.Create(filepath.Join(dir, id+".lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if err := unix.Flock(int(writer.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if busy, err := agent.PrivateSessionWriterBusy(id); err != nil || !busy {
		t.Fatalf("locked thread: busy = %v, error = %v", busy, err)
	}
	if err := unix.Flock(int(writer.Fd()), unix.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if busy, err := agent.PrivateSessionWriterBusy(id); err != nil || busy {
		t.Fatalf("released thread: busy = %v, error = %v", busy, err)
	}
}
