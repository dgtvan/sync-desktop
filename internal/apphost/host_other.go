//go:build !windows

// Package apphost implements the parts of the deployment standard that the running
// app is responsible for. The named mutex and events are Windows concepts; on other
// platforms the app simply runs.
package apphost

import (
	"fmt"
	"os"
)

// Guard is a no-op outside Windows.
type Guard struct{}

// Acquire always succeeds off Windows.
func Acquire(string) (*Guard, bool, error) { return &Guard{}, true, nil }

// WatchExit does nothing off Windows: there is no install script to answer.
func (g *Guard) WatchExit(string, func() bool, func()) error { return nil }

// Release does nothing off Windows.
func (g *Guard) Release() {}

// ErrorBox falls back to stderr where there is no message box.
func ErrorBox(title, text string) {
	fmt.Fprintf(os.Stderr, "%s: %s\n", title, text)
}
