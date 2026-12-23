//go:build !darwin

package hw

import "context"

// IsRosetta is always false outside macOS.
func IsRosetta(context.Context) bool { return false }
