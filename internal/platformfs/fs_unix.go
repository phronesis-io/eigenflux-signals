//go:build !windows

package platformfs

import "os"

func protectDir(path string) error              { return os.Chmod(path, 0700) }
func OpenPrivate(path string) (*os.File, error) { return os.Open(path) }
func PrepareExecutable(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	// Already-executable immutable/readonly caches need no metadata write.
	if info.Mode().Perm()&0100 != 0 {
		return nil
	}
	return os.Chmod(path, 0700)
}
func Replace(from, to string) error { return os.Rename(from, to) }
func SyncDir(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
