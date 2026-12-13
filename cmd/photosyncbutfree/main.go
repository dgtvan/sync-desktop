// Command photosyncbutfree receives photos and videos from the PhotoSync mobile app.
//
// It advertises itself over multicast DNS the way the app's desktop companion does,
// serves the device protocol on the advertised port, and offers a local web page for
// settings and a live transfer log. See docs/protocol.md for the wire format.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/dgtvan/photosync-but-free/internal/config"
	"github.com/dgtvan/photosync-but-free/internal/mdnsd"
	"github.com/dgtvan/photosync-but-free/internal/receiver"
	"github.com/dgtvan/photosync-but-free/internal/state"
	"github.com/dgtvan/photosync-but-free/internal/traymenu"
	"github.com/dgtvan/photosync-but-free/internal/webui"
)

func main() {
	headless := flag.Bool("headless", false, "run without a tray icon")
	open := flag.Bool("open", false, "open the web interface on start")
	flag.Parse()

	cfg, err := config.Load()
	if err != nil {
		log.Printf("config: %v (continuing with defaults)", err)
	}
	current := cfg.Get()

	if err := os.MkdirAll(current.Destination, 0o755); err != nil {
		log.Printf("destination %s: %v", current.Destination, err)
	}

	st := state.New()

	rec := receiver.New(cfg, st)
	if err := rec.Start(); err != nil {
		fatal("Cannot listen on port %d: %v\n\nAnother PhotoSync receiver may already be running.",
			current.Port, err)
	}
	defer rec.Stop()

	ui := webui.New(cfg, st)
	if err := ui.Start(); err != nil {
		log.Printf("web interface: %v", err)
	}
	defer ui.Stop()

	ip, err := mdnsd.OutboundIP()
	if err != nil {
		log.Printf("network address: %v", err)
	} else {
		ui.SetAddress(fmt.Sprintf("%s:%d", ip, current.Port))
		responder := mdnsd.New(current.DeviceName, mdnsd.SanitizeHost(current.DeviceName),
			current.Port, ip)
		if err := responder.Start(); err != nil {
			// Discovery can fail (another mDNS responder, a locked-down network) without
			// stopping transfers: the app can still add this computer by IP.
			log.Printf("discovery: %v - add %s:%d manually in the app",
				err, ip, current.Port)
		} else {
			defer responder.Stop()
		}
	}

	log.Printf("PhotoSyncButFree ready - device %q, port %d, saving to %s",
		current.DeviceName, current.Port, current.Destination)
	if url := ui.URL(); url != "" {
		log.Printf("web interface at %s", url)
		if *open {
			webui.OpenBrowser(url)
		}
	}

	if *headless {
		waitForSignal()
		return
	}

	tray := traymenu.New(cfg, st, ui, func() {
		rec.Stop()
		ui.Stop()
	})
	tray.Run()
}

func waitForSignal() {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
}

// fatal reports a startup failure in a way a double-clicked app can still show.
func fatal(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	log.Print(msg)
	logPath := filepath.Join(config.Dir(), "startup-error.log")
	_ = os.MkdirAll(filepath.Dir(logPath), 0o755)
	_ = os.WriteFile(logPath, []byte(msg+"\n"), 0o644)
	os.Exit(1)
}
