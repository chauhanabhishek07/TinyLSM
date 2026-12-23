//go:build windows

package engine

// syncDir is a no-op on Windows: a directory handle cannot be flushed
// there, and the OS does not require it.
func syncDir(dir string) error { return nil }
