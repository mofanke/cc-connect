package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestListSubDirs_SkipsHiddenAndFiles(t *testing.T) {
	d := t.TempDir()
	os.Mkdir(filepath.Join(d, "b"), 0o755)
	os.Mkdir(filepath.Join(d, "a"), 0o755)
	os.Mkdir(filepath.Join(d, ".hidden"), 0o755)
	os.WriteFile(filepath.Join(d, "f.txt"), nil, 0o644)
	got, err := listSubDirs(d)
	if err != nil || len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestParseDirBrowseArgs(t *testing.T) {
	p, path := parseDirBrowseArgs(" 2 /tmp/my dir")
	if p != 2 || path != "/tmp/my dir" {
		t.Fatalf("got %d %q", p, path)
	}
	p, path = parseDirBrowseArgs("/tmp/x")
	if p != 1 || path != "/tmp/x" {
		t.Fatalf("got %d %q", p, path)
	}
}
