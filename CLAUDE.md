# SyncDesktop

A desktop receiver for the PhotoSync mobile app. Receiving only; see
[docs/protocol.md](docs/protocol.md) for the wire format and how it was established.

## Deployment

This app follows the App deployment standard v2.5
(https://github.com/dgtvan/local-app-deployment-strategy).

After every change to the app that builds cleanly, deploy it from the repo root (sandbox disabled):

    cmd //c deploy.cmd /quiet

Keep that command relative. Never write an absolute path to this repo in it or anywhere else: the working
folder gets renamed, moved and cloned.

Report the result in one line by exit code: 0 installed and running · 3 the app is busy, ask the user to close
it and run again · 1 error (show output). Never pass -Force unless the user asks.

## Protocol work

The protocol is undocumented by the vendor and was derived by observing traffic. When the app
changes behaviour in a new version, re-derive it with the Python tools in `tools/recon/`
(`fake_companion.py` logs every request verbatim) rather than guessing, and update
`docs/protocol.md` with what is actually observed.

Captures contain real photos and device names: they stay in `captures/`, which is gitignored.
Never commit a device name, a hostname or a transferred file.
