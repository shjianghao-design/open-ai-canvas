//go:build !windows

package app

import "os"

func syncDirectory(dir *os.File) error {
	return dir.Sync()
}
