// Package traymenu puts PhotoSyncButFree in the system tray.
package traymenu

import (
	_ "embed"
	"fmt"

	"fyne.io/systray"

	"github.com/dgtvan/photosync-but-free/internal/config"
	"github.com/dgtvan/photosync-but-free/internal/state"
	"github.com/dgtvan/photosync-but-free/internal/webui"
)

//go:embed assets/icon.ico
var iconData []byte

// Menu wires the tray icon to the rest of the app.
type Menu struct {
	cfg  *config.Store
	st   *state.State
	ui   *webui.Server
	quit func()
}

// New creates the tray controller.
func New(cfg *config.Store, st *state.State, ui *webui.Server, quit func()) *Menu {
	return &Menu{cfg: cfg, st: st, ui: ui, quit: quit}
}

// Run takes over the main thread until the user quits. Everything else runs in
// goroutines started before this is called.
func (m *Menu) Run() {
	systray.Run(m.onReady, m.onExit)
}

func (m *Menu) onReady() {
	systray.SetIcon(iconData)
	systray.SetTitle("PhotoSyncButFree")

	open := systray.AddMenuItem("Open PhotoSyncButFree", "Settings and transfer log")
	folder := systray.AddMenuItem("Open destination folder", "Where received files are saved")
	systray.AddSeparator()
	pause := systray.AddMenuItem("Pause", "Stop accepting transfers from the app")
	systray.AddSeparator()
	status := systray.AddMenuItem("", "")
	status.Disable()
	systray.AddSeparator()
	quit := systray.AddMenuItem("Quit", "Stop PhotoSyncButFree")

	// The web page can change the same setting, so the tray follows the config
	// rather than its own idea of the state.
	go m.refresh(status, pause)

	go func() {
		for {
			select {
			case <-open.ClickedCh:
				if url := m.ui.URL(); url != "" {
					webui.OpenBrowser(url)
				}
			case <-folder.ClickedCh:
				webui.OpenPath(m.cfg.Get().Destination)
			case <-pause.ClickedCh:
				_ = m.cfg.SetReceiving(!m.cfg.Get().Receiving)
				m.syncPause(pause)
			case <-quit.ClickedCh:
				systray.Quit()
				return
			}
		}
	}()
}

// refresh keeps the status line and the Pause/Resume label in step with reality,
// including changes made from the web page.
func (m *Menu) refresh(status, pause *systray.MenuItem) {
	for range ticker() {
		m.syncPause(pause)

		snap := m.st.Snapshot()
		receiving := m.cfg.Get().Receiving

		var label string
		switch {
		case len(snap.Active) > 0:
			f := snap.Active[0]
			if len(snap.Active) > 1 {
				label = fmt.Sprintf("Receiving %d files", len(snap.Active))
			} else if f.Size > 0 {
				label = fmt.Sprintf("Receiving %s (%d%%)", f.Name, f.Received*100/f.Size)
			} else {
				label = fmt.Sprintf("Receiving %s", f.Name)
			}
		case !receiving:
			label = "Paused"
		case snap.Session != nil && snap.Session.Active:
			// The phone has opened a transfer but is not sending yet, typically
			// because it is converting video first.
			label = fmt.Sprintf("Waiting for %s to send %d file(s)",
				snap.Session.Device, snap.Session.FileCount)
		default:
			label = fmt.Sprintf("%d files received", snap.Totals.Files)
		}
		status.SetTitle(label)
		systray.SetTooltip("PhotoSyncButFree - " + label)
	}
}

// syncPause labels the menu entry with the action it performs, matching the web page.
func (m *Menu) syncPause(pause *systray.MenuItem) {
	if m.cfg.Get().Receiving {
		pause.SetTitle("Pause")
		pause.SetTooltip("Stop accepting transfers from the app")
	} else {
		pause.SetTitle("Resume")
		pause.SetTooltip("Accept transfers from the app again")
	}
}

func (m *Menu) onExit() {
	if m.quit != nil {
		m.quit()
	}
}

// Quit closes the tray, ending the app. Used when an install asks it to close.
func Quit() {
	systray.Quit()
}
