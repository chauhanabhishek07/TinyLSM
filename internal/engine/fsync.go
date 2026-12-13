package engine

import (
	"os"
	"path/filepath"
)

// createFileSync opens (or creates) a file and makes sure the file's
// existence is durable by syncing its parent directory.
func createFileSync(file string) (*os.File, error) {
	fp, err := os.OpenFile(file, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}
	if err = syncDir(filepath.Dir(file)); err != nil {
		_ = fp.Close()
		return nil, err
	}
	return fp, nil
}
