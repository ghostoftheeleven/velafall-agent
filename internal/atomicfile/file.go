// Package atomicfile stages files on the destination volume before replacement.
package atomicfile

import (
	"os"
	"path/filepath"
)

// Stage writes and flushes a sibling of path. A zero mode keeps CreateTemp's
// private permissions. The caller must rename or remove the returned file.
func Stage(path, pattern string, data []byte, mode os.FileMode) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(path), pattern)
	if err != nil {
		return "", err
	}
	if _, err = f.Write(data); err == nil && mode != 0 {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// Write replaces path after staging. Callers that need directory durability
// must additionally sync the directory on platforms supporting it.
func Write(path, pattern string, data []byte, mode os.FileMode) error {
	temp, err := Stage(path, pattern, data, mode)
	if err != nil {
		return err
	}
	defer os.Remove(temp)
	return os.Rename(temp, path)
}
