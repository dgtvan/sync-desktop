//go:build !windows && !linux && !darwin && !freebsd && !netbsd && !openbsd

package mdnsd

func setReusePort(uintptr) error { return nil }
