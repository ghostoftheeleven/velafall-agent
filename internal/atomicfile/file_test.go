package atomicfile

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestStagedReplacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "current")
	if err := Write(path, ".stage-*", []byte("old"), 0); err != nil {
		t.Fatal(err)
	}
	check := func(path, content string, mode os.FileMode) {
		t.Helper()
		if data, err := os.ReadFile(path); err != nil || string(data) != content {
			t.Fatalf("read %q: %q, %v", path, data, err)
		}
		if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != mode {
			t.Fatalf("wrong permissions on %s", path)
		}
	}
	staged, err := Stage(path, ".stage-*.exe", []byte("new"), 0755)
	if err != nil || filepath.Dir(staged) != dir {
		t.Fatalf("wrong staging location %q: %v", staged, err)
	}
	check(path, "old", 0600)
	check(staged, "new", 0755)
	if err := os.Rename(staged, path); err != nil {
		t.Fatal(err)
	}
	check(path, "new", 0755)
	if err := Write(path, ".stage-*", []byte("status"), 0644); err != nil {
		t.Fatal(err)
	}
	check(path, "status", 0644)
}

func TestWriteCleansFailedReplacement(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "parent")
	if err := os.Mkdir(dst, 0700); err != nil {
		t.Fatal(err)
	}
	if err := Write(dst, ".stage-*", []byte("data"), 0); err == nil {
		t.Fatal("unexpected replacement of a directory")
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 || !files[0].IsDir() {
		t.Fatalf("left a temporary file or modified directory: %v, %v", files, err)
	}
	if _, err := Stage(filepath.Join(dir, "absent", "file"), ".stage-*", nil, 0); err == nil {
		t.Fatal("unexpected success in missing directory")
	}
}
