//go:build !darwin && !linux

package store

import "errors"

func diskOf(string) (free, size int64, err error) {
	return 0, 0, errors.New("reading a volume's free space is written for Linux and macOS alone")
}
