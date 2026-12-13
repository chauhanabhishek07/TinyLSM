//go:build !windows

package engine

import "os"

// syncDir flushes a directory's entries to disk, so a newly created
// file is not lost on power failure.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
