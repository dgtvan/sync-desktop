//go:build windows

package mdnsd

import "syscall"

// setReuseAddr lets this socket share UDP 5353 with the operating system's own
// mDNS responder, which already holds the port on most Windows installs.
func setReuseAddr(fd uintptr) error {
	return syscall.SetsockoptInt(syscall.Handle(fd), syscall.SOL_SOCKET,
		syscall.SO_REUSEADDR, 1)
}
