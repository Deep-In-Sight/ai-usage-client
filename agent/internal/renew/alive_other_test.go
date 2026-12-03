//go:build !linux && !darwin && !windows

package renew

func alive(int) bool { return false }
