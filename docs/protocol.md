# PhotoSync device protocol — observed behaviour

Derived by black-box observation of traffic between an iPhone running **PhotoSync 4.11**
(iOS 26.6.2) and a stand-in receiver on the same LAN. Nothing here comes from vendor source
or documentation; the vendor publishes none of it. Verified end to end: a real Live Photo
(JPG + MOV) was transferred from the app and received byte-complete.

## 1. Discovery

The app browses multicast DNS for `_photosync._tcp.local` (PTR), repeatedly while a target
list is open. Publish the usual record set to be listed:

| Record | Contents |
|--------|----------|
| PTR | `<instance>._photosync._tcp.local` |
| SRV | `<host>.local` : `35722` |
| TXT | Not required. An empty TXT set is accepted. |
| A   | the receiver's IPv4 address |

Ports: **35722** (Windows Companion), **9000** (Mac Companion). The app also accepts a
manually entered IP and port, which bypasses discovery entirely.

## 2. Transport

**Plain HTTP/1.1. No TLS, no certificate pinning.** Two different clients inside the app:

- discovery/liveness — `User-Agent: PhotoSync/4.11 (iPhone; iOS 26.6.2; Scale/3.00)`
- transfer — `User-Agent: PhotoSync/618 CFNetwork/3860.700.2 Darwin/25.6.0`

A transfer carries `X-Session: <UUID>` on every request. The uploader advertises the IETF
resumable-uploads draft (`Upload-Draft-Interop-Version: 6`, `Upload-Complete: ?1`), so
chunked/resumable uploads are likely available for large files even though this capture was
sent whole.

Non-ASCII values are **base64-encoded UTF-8** in `X-PhotoSync-*` headers; the `/startTransfer`
body carries them as raw UTF-8 instead.

## 3. `GET /alive` — identity and liveness

Polled before listing a device and used to drop devices that stop answering. **HTTP 200 is not
enough**: a body the app cannot parse leaves it searching forever (empty, `OK`, `1`,
`{"status":"ok"}`, `{"alive":true}` were all rejected).

The genuine shape, read from the iOS app's own server (it is itself a receiver):

```json
{ "system": "iPhone", "devicetype": "Phone",
  "servicename": "iPhone Ảnh", "photokit": "1" }
```

A receiver identifying as a computer is accepted with:

```json
{ "system": "Windows", "devicetype": "Computer", "servicename": "PhotoSyncButFree" }
```

Served as `Content-Type: application/json`.

## 4. Transfer sequence

```
PUT /stopTransfer      (clears any stale session)
PUT /startTransfer     (session metadata)
GET /alive             (re-check)
PUT /<filename>        (one per file, raw body)
PUT /<filename>        ...
PUT /stopTransfer      (ends the session)
```

A plain `200 OK` with body `{}` is accepted at every step; the app reports success.

### `PUT /startTransfer`

Headers: `X-PhotoSync-Filecount`, `X-PhotoSync-Devicename` (b64), `X-PhotoSync-Albumname`
(b64), `X-PhotoSync-Devicemodel` (plain), `X-PhotoSync-Devicetype` (b64),
`X-PhotoSync-Create-Subdirs` (`true`/`false`), `X-Session`.

Body — newline-separated UTF-8, repeating the same facts:

```
iPhone Ảnh      device name
Recents              album name
1                    file count
iPhone               device model
```

### `PUT /<filename>` — the file itself

The path is the filename. **The body is the raw file**, not multipart form data.

| Header | Example | Meaning |
|--------|---------|---------|
| `X-PhotoSync-Filename` | b64 `IMG_0667.MOV` | authoritative filename |
| `X-PhotoSync-Parentfolder` | b64 `Recents` | album, for subfolder placement |
| `X-PhotoSync-CreationDate` | `1797136349` | unix epoch |
| `X-PhotoSync-ModificationDate` | `1797136703` | unix epoch |
| `X-PhotoSync-Resourcelist` | b64 `["IMG_0667.JPG","IMG_0667.MOV"]` | **all parts of one asset** (Live Photo pairing) |
| `X-PhotoSync-Currenttransfer` / `-Filecount` | `1` / `1` | progress |
| `X-PhotoSync-Favorite`, `X-Favorite` | `0` | favourite flag |
| `X-PhotoSync-ResourceAssetID` | `F376A27C-…/L0/001` | source asset id |
| `X-RecordTime` | `1797136349.06` | capture time, sub-second |
| `X-NoCount` | `true` | present on the secondary part only |
| `Content-Length` | `5583190` | exact body length |
| `Content-Type` | `image/jpeg` | **unreliable** — sent as `image/jpeg` for a `.MOV` |

Trust `X-PhotoSync-Filename` and the file's own magic bytes, never `Content-Type`.

### `PUT /stopTransfer`

Body is the 6-byte literal `action`. Sent both before and after a transfer.

## 5. Verified capture

One Live Photo, two `PUT`s in a single session:

| File | Bytes | Verified |
|------|-------|----------|
| `IMG_0667.MOV` | 5,583,190 | QuickTime `ftypqt` header, length matches `Content-Length` |
| `IMG_0667.JPG` | 3,524,174 | JPEG/Exif header, length matches `Content-Length` |

## 6. The app's own web server (reference only)

Web Access makes the phone serve a browser UI on **8080** — a different surface, same embedded
server: `/listAlbum/<n>`, `/posterImage/<n>`, `/uploadImage/data`,
`/uploadImageAlbumSelect/<uuid>/L0/040`. Unknown paths return a bare 404. Useful as a second
source for the vendor's conventions, and it is where the genuine `/alive` shape came from.

## 7. Large files, and conversion before sending

Observed with a 1.9 GB video:

- **No chunking.** The app sends one `PUT` with the whole body and `Upload-Complete: ?1`, even
  at 1.9 GB, although it advertises `Upload-Draft-Interop-Version: 6`. A receiver still has to
  handle the chunked case, since the app declares it, but it is not what happens in practice.
- **The phone may convert video first.** It sends `PUT /startTransfer` announcing the batch and
  then goes quiet, sometimes for minutes, while it converts ("Compressing Video" on its screen)
  before the first byte arrives. This is the app's own video-format setting; nothing in the
  protocol asks for it and the receiver cannot influence it.
- Throughput over Wi-Fi reached ~32 MB/s on the same LAN.

## 8. Still unknown
- Whether any response body beyond `{}` is ever required or acted upon.
- Access-password / pairing behaviour, if the Companion offers one.
- Desktop-to-phone sending (out of scope for the receiver).
