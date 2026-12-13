//go:build windows

// Package apphost implements the parts of the deployment standard that the running
// app is responsible for: one instance at a time, and closing when the installer
// asks unless work is in progress.
package apphost

import (
	"golang.org/x/sys/windows"
)

// Guard holds the single-instance mutex and the close-request events.
type Guard struct {
	mutex   windows.Handle
	exit    windows.Handle
	refused windows.Handle
}

func name(appID, suffix string) *uint16 {
	p, err := windows.UTF16PtrFromString(`Local\` + appID + "-" + suffix)
	if err != nil {
		return nil
	}
	return p
}

// Acquire takes the single-instance mutex. It reports first=false when another
// copy of the app already holds it, in which case the caller must exit silently.
func Acquire(appID string) (*Guard, bool, error) {
	h, err := windows.CreateMutex(nil, false, name(appID, "SingleInstance"))
	if err == windows.ERROR_ALREADY_EXISTS {
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
		return nil, false, nil
	}
	if err != nil && h == 0 {
		return nil, true, err
	}
	return &Guard{mutex: h}, true, nil
}

// WatchExit creates the close-request events and answers them for the life of the
// app. canExit reports whether the app is idle; onExit performs the shutdown.
//
// A refusal signals ExitRefused and leaves the app running, so an install never
// cuts a transfer short.
func (g *Guard) WatchExit(appID string, canExit func() bool, onExit func()) error {
	exit, err := windows.CreateEvent(nil, 0, 0, name(appID, "Exit"))
	if err != nil && exit == 0 {
		return err
	}
	refused, err := windows.CreateEvent(nil, 0, 0, name(appID, "ExitRefused"))
	if err != nil && refused == 0 {
		_ = windows.CloseHandle(exit)
		return err
	}
	g.exit, g.refused = exit, refused

	go func() {
		for {
			if _, err := windows.WaitForSingleObject(exit, windows.INFINITE); err != nil {
				return
			}
			if canExit() {
				onExit()
				return
			}
			_ = windows.SetEvent(refused)
		}
	}()
	return nil
}

// Release drops the handles.
func (g *Guard) Release() {
	for _, h := range []windows.Handle{g.refused, g.exit, g.mutex} {
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
	}
}

// ErrorBox shows a message the user must dismiss. Used when the app is started
// without the data folder it is required to be given.
func ErrorBox(title, text string) {
	t, err1 := windows.UTF16PtrFromString(text)
	c, err2 := windows.UTF16PtrFromString(title)
	if err1 != nil || err2 != nil {
		return
	}
	const MB_OK, MB_ICONERROR, MB_SETFOREGROUND = 0x0, 0x10, 0x10000
	_, _ = windows.MessageBox(0, t, c, MB_OK|MB_ICONERROR|MB_SETFOREGROUND)
}
