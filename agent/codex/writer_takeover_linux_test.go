package codex

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestPrivateSessionWriterImpact_DetectsWritableLocks(t *testing.T) {
	location := filepath.Join(t.TempDir(), "thread.lock")
	writer, err := os.Create(location)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if err := unix.Flock(int(writer.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	var stat unix.Stat_t
	if err := unix.Stat(location, &stat); err != nil {
		t.Fatal(err)
	}
	key := writerLockLocation{uint64(unix.Major(uint64(stat.Dev))), uint64(unix.Minor(uint64(stat.Dev))), stat.Ino}
	names := map[writerLockLocation]string{key: "thread.lock"}
	owners, err := linuxSessionLockOwners(names)
	if err != nil || owners["thread.lock"] != os.Getpid() {
		t.Fatalf("owners = %v, err = %v", owners, err)
	}
	if _, err := standaloneWriterStart(os.Getpid()); err == nil {
		t.Fatal("the current process must never be eligible for takeover")
	}
}
