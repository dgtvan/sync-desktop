//go:build !windows

package mdnsd

import "syscall"

// setReuseAddr lets this socket share UDP 5353 with any other mDNS responder.
func setReuseAddr(fd uintptr) error {
	if err := syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET,
		syscall.SO_REUSEADDR, 1); err != nil {
		return err
	}
	// Linux and the BSDs additionally need SO_REUSEPORT for a shared bind.
	return setReusePort(fd)
}
