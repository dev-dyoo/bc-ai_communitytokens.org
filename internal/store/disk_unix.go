//go:build darwin || linux

package store

import "syscall"

// diskOf is the space that this process may still fill on the volume of dir, and the volume's size, in bytes.
func diskOf(dir string) (free, size int64, err error) {
	var v syscall.Statfs_t
	if err := syscall.Statfs(dir, &v); err != nil {
		return 0, 0, err
	}
	// The fields' types differ from system to system. A volume's bytes fit in a float64 to within a block.
	block := float64(v.Bsize)
	return int64(float64(v.Bavail) * block), int64(float64(v.Blocks) * block), nil
}
