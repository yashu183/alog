//go:build !unix

package store

import "os"

// TODO: use LockFileEx on Windows.
func lockFile(f *os.File) error   { return nil }
func unlockFile(f *os.File) error { return nil }
