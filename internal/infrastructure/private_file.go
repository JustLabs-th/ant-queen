package infrastructure

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Controller state lives in single files that only the controller's account may read.
// Each error names the file's purpose, never its contents.

func requirePrivateDirectory(path, purpose string) error {
	info, err := os.Lstat(filepath.Dir(path))
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("%s directory must exist and be private (0700)", purpose)
	}
	return nil
}

func readPrivateFile(path, purpose string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("%s must be a private regular file", purpose)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	b, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(b)) > limit {
		return nil, fmt.Errorf("%s exceeds bounds or cannot be read", purpose)
	}
	return b, nil
}

// writePrivateFile replaces the file in one rename, so a reader or a crash sees either
// the old content or the new one.
func writePrivateFile(path, purpose string, b []byte) error {
	if err := requirePrivateDirectory(path, purpose); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".queen-private-*")
	if err != nil {
		return fmt.Errorf("cannot write %s", purpose)
	}
	defer os.Remove(file.Name())
	_, err = file.Write(b)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err != nil || closeErr != nil {
		return fmt.Errorf("cannot write %s", purpose)
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return errors.New("cannot replace " + purpose)
	}
	// The rename has already committed, so syncing the directory is best effort.
	if dir, err := os.Open(filepath.Dir(path)); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}
