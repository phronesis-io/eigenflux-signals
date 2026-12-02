// Package platformfs supplies private directories and durable same-volume replacement.
package platformfs

import (
	"errors"
	"os"
)

func PrivateDir(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("private path must be a real directory")
	}
	return protectDir(path)
}
