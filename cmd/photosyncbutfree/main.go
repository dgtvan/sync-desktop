// Command photosyncbutfree receives photos and videos from the PhotoSync mobile app.
//
// It advertises itself over multicast DNS the way the app's desktop companion does,
// serves the device protocol on the advertised port, and offers a local web page for
// settings and a live transfer log. See docs/protocol.md for the wire format.
//
// Deployment follows the App deployment standard v2.4: the data folder arrives as
// --data-dir, one instance runs at a time, and the app closes when asked unless a
// transfer is in progress.
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/dgtvan/photosync-but-free/internal/apphost"
	"github.com/dgtvan/photosync-but-free/internal/config"
	"github.com/dgtvan/photosync-but-free/internal/mdnsd"
	"github.com/dgtvan/photosync-but-free/internal/receiver"
	"github.com/dgtvan/photosync-but-free/internal/state"
	"github.com/dgtvan/photosync-but-free/internal/traymenu"
	"github.com/dgtvan/photosync-but-free/internal/webui"
)

// appID matches the identifier the deployment scripts use for the mutex, the events,
// the Run value and the install folder.
const appID = "PhotoSyncButFree"

// appName is the display name shown to the user.
const appName = "PhotoSync But Free"

func main() {
	dataDir := flag.String("data-dir", "", "folder for settings, logs and state")
	headless := flag.Bool("headless", false, "run without a tray icon")
	open := flag.Bool("open", false, "open the web interface on start")
	flag.Parse()

	// The single-instance check comes before everything else, so a second launch
	// writes nothing and shows nothing.
	guard, first, err := apphost.Acquire(appID)
	if err != nil {
		apphost.ErrorBox(appName, "Could not start: "+err.Error())
		os.Exit(1)
	}
	if !first {
		// A resident app exits silently when it is already running.
		os.Exit(0)
	}
	defer guard.Release()

	if *dataDir == "" {
		apphost.ErrorBox(appName, appName+" was started without --data-dir.\n\n"+
			"Start it from the Start Menu shortcut.")
		os.Exit(1)
	}

	// Everything the app needs is created here, on every start, not by the scripts.
	if err := os.MkdirAll(*dataDir, 0o755); err != nil {
		apphost.ErrorBox(appName, "Cannot use the data folder "+*dataDir+":\n\n"+err.Error())
		os.Exit(1)
	}
	closeLog := startLogging(*dataDir)
	defer closeLog()

	cfg, err := config.Load(*dataDir)
	if err != nil {
		log.Printf("settings: %v (continuing with defaults)", err)
	}
	current := cfg.Get()

	if err := os.MkdirAll(current.Destination, 0o755); err != nil {
		log.Printf("destination %s: %v", current.Destination, err)
	}

	st := state.New()

	rec := receiver.New(cfg, st)
	if err := rec.Start(); err != nil {
		log.Printf("listen on port %d: %v", current.Port, err)
		apphost.ErrorBox(appName, fmt.Sprintf(
			"Cannot listen on port %d.\n\nAnother copy of the receiver may be running.\n\n%v",
			current.Port, err))
		os.Exit(1)
	}
	defer rec.Stop()

	ui := webui.New(cfg, st)
	if err := ui.Start(); err != nil {
		log.Printf("web interface: %v", err)
	}
	defer ui.Stop()

	if ip, err := mdnsd.OutboundIP(); err != nil {
		log.Printf("network address: %v", err)
	} else {
		ui.SetAddress(fmt.Sprintf("%s:%d", ip, current.Port))
		responder := mdnsd.New(current.DeviceName, mdnsd.SanitizeHost(current.DeviceName),
			current.Port, ip)
		if err := responder.Start(); err != nil {
			// Discovery can fail (another mDNS responder, a locked-down network) without
			// stopping transfers: the app can still be added by IP.
			log.Printf("discovery: %v - add %s:%d manually in the app", err, ip, current.Port)
		} else {
			defer responder.Stop()
		}
	}

	log.Printf("%s ready - device %q, port %d, data %s, saving to %s",
		appName, current.DeviceName, current.Port, *dataDir, current.Destination)
	if url := ui.URL(); url != "" {
		log.Printf("web interface at %s", url)
		if *open {
			webui.OpenBrowser(url)
		}
	}

	stop := make(chan struct{})
	// An install asks the app to close. A transfer in progress is the one reason to
	// refuse: cutting it short would leave a partial file and lose the batch.
	if err := guard.WatchExit(appID, func() bool { return idle(st) },
		func() {
			log.Printf("closing at the installer's request")
			close(stop)
			if !*headless {
				traymenu.Quit()
			}
		},
	); err != nil {
		log.Printf("close-request events: %v", err)
	}

	if *headless {
		waitForSignal(stop)
		return
	}

	traymenu.New(cfg, st, ui, func() {
		rec.Stop()
		ui.Stop()
	}).Run()
}

// openSessionGrace bounds how long an announced-but-silent transfer keeps the app
// alive. The phone opens a transfer and may convert video for minutes before sending
// anything, so an open session counts as busy - but a session the phone abandoned
// must not block an install forever.
const openSessionGrace = 15 * time.Minute

// idle reports whether the app can close without losing a transfer.
func idle(st *state.State) bool {
	snap := st.Snapshot()
	if len(snap.Active) > 0 {
		return false
	}
	if snap.Session != nil && snap.Session.Active &&
		time.Since(snap.Session.StartedAt) < openSessionGrace {
		return false
	}
	return true
}

// startLogging sends the log to a file in the data folder.
//
// The release build is linked with -H windowsgui, which leaves os.Stderr invalid.
// io.MultiWriter stops at the first writer that errors, so pairing the file with a
// broken stderr silently threw the log away; this writer keeps going instead.
func startLogging(dataDir string) func() {
	dir := filepath.Join(dataDir, "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return func() {}
	}
	f, err := os.OpenFile(filepath.Join(dir, "app.log"),
		os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return func() {}
	}
	log.SetOutput(bestEffortWriter{f, os.Stderr})
	log.Printf("--- started ---")
	return func() { _ = f.Close() }
}

// bestEffortWriter writes to every destination and ignores the ones that fail, so a
// console that isn't there cannot stop the log file from being written.
type bestEffortWriter []io.Writer

func (w bestEffortWriter) Write(p []byte) (int, error) {
	for _, dst := range w {
		if dst != nil {
			_, _ = dst.Write(p)
		}
	}
	return len(p), nil
}

func waitForSignal(stop <-chan struct{}) {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	select {
	case <-sig:
	case <-stop:
	}
}
