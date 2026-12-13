//go:build linux

package mdnsd

import "syscall"

const soReusePort = 15

func setReusePort(fd uintptr) error {
	return syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, soReusePort, 1)
}
