# PhotoSyncButFree

A desktop receiver for the **PhotoSync** mobile app. Your phone sees this computer in its
transfer list and sends photos and videos straight to a folder you choose, over your own
Wi-Fi. Nothing leaves the local network.

It implements the receiving side only — the app pushes, this listens. The protocol was
worked out by watching traffic between a phone and a stand-in receiver; see
[docs/protocol.md](docs/protocol.md) for what it does and how it was established.

## What it does

- Appears in the app's device list automatically, via multicast DNS (`_photosync._tcp`).
- Receives photos and videos, including Live Photo pairs, with their original filenames.
- Keeps the date the photo was taken as the file's timestamp.
- Sorts arrivals into subfolders by device, album or date — your choice.
- Skips files already received, instead of making duplicates.
- Lives in the system tray, with a local web page for settings and a live transfer log.

## Installing it

```cmd
deploy.cmd
```

That builds it, installs it for your account and starts it. Then on the phone: open PhotoSync,
tap the sync button, and pick this computer. If it is not listed, use **Add device manually
(IP)** with the address shown on the PhotoSyncButFree page.

Settings are editable from the web page — destination folder, subfolder layout, file
timestamps, the name the phone sees, and the listening port (default **35722**) — and are
stored in `settings.json` in the data folder.

## Deployment

This app follows the [App deployment standard
v2.4](https://github.com/dgtvan/local-app-deployment-strategy).

It is a **resident** app: it has to be listening whenever the phone decides to send, so it
starts at sign-in through the HKCU Run value. A second launch exits silently.

| | |
|---|---|
| Installed to | `%LOCALAPPDATA%\VanDang\PhotoSyncButFree\app\` |
| Data (settings, logs) | `%LOCALAPPDATA%\VanDang\PhotoSyncButFree\data\` |
| Received photos | the destination folder in settings; never touched by uninstall |
| Scripts | `build.cmd`, `install.cmd`, `uninstall.cmd`, `deploy.cmd` (add `/quiet` to skip the pause) |

**Busy**, for the close request an install sends, means **a transfer is under way**: either
files are arriving, or the phone has announced a batch and has not sent it yet — it may spend
minutes converting video first, and closing in that gap loses the batch. An announced batch
stops counting as busy after 15 minutes, so a transfer the phone abandoned cannot block an
install forever. Any other time the app closes on request; `-Force` ends it regardless.

The app takes its data folder from `--data-dir` and has no default; started without it, it
shows an error and exits. To try a build against scratch data without disturbing the
installed one:

```cmd
dist\photosyncbutfree.exe --data-dir C:\Temp\psbf-scratch
```

## Development

```sh
go test ./...
dist\photosyncbutfree.exe --data-dir <scratch> -headless -open   # run without the tray
```

The tests replay the captured protocol against the receiver, so they cover filename handling,
subfolder placement, timestamps, duplicate policy and path-escape safety without needing a phone.

`tools/recon/` holds the Python tools used to work the protocol out in the first place: an mDNS
sniffer, a prober, and a stand-in receiver that logs every request verbatim. They are still the
quickest way to investigate a behaviour change in a new app version.

## Scope and limits

Receiving only. Sending from desktop to phone, phone-to-phone transfer and the app's cloud
targets are out of scope. Large-file chunked uploads are handled but have not been exercised
against a real multi-gigabyte transfer yet.

This is an independent, clean-room implementation built for interoperability. It is not
affiliated with or endorsed by the makers of PhotoSync, contains none of their code, and does
not bundle their name or assets in anything it ships.

## Credits

The tray icon is ["photo gallery" by Freepik](https://www.flaticon.com/free-icon/photo-gallery_2914180),
from [Flaticon](https://www.flaticon.com/). The source artwork is kept at
`assets/icon-source.png`; `tools/make_icon.py` converts it into the multi-size `.ico`
the tray needs.
