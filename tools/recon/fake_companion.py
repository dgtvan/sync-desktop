"""Phase 0 probe: advertise a _photosync._tcp service and log everything the phone sends.

Answers mDNS browse queries so the desktop can appear in the PhotoSync app's target list,
and logs every byte that arrives on the listening ports. The listener is deliberately not
HTTP-only: it sniffs the first bytes so that TLS handshakes and non-HTTP framing are
recorded rather than lost to a parser error.

Usage:
  python fake_companion.py --name FreeSync --ports 35722,9000,8080 --seconds 1800
  python fake_companion.py --txt version=4.4 --txt platform=windows
"""
import argparse
import base64
import datetime
import json
import pathlib
import re
import socket
import socketserver
import struct
import sys
import threading
import time

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import dnsparse

GROUP, MDNS_PORT = "224.0.0.251", 5353
SERVICE = ["_photosync", "_tcp", "local"]
LOG_DIR = pathlib.Path("captures/http")
HTTP_RE = re.compile(rb"^(GET|POST|PUT|HEAD|OPTIONS|DELETE|PROPFIND|MKCOL|MOVE|PATCH) \S+ HTTP/1\.[01]\r\n")

LADDER = False
# Shape copied from the genuine implementation's own /alive response.
ALIVE_IDENTITY = {"system": "Windows", "devicetype": "Computer", "servicename": "FreeSync"}
_seq_lock = threading.Lock()
_seq = 0


def next_seq():
    global _seq
    with _seq_lock:
        _seq += 1
        return _seq


def log_event(kind, **fields):
    rec = {"n": next_seq(), "time": datetime.datetime.now().isoformat(timespec="milliseconds"),
           "kind": kind, **fields}
    LOG_DIR.mkdir(parents=True, exist_ok=True)
    with (LOG_DIR / "events.jsonl").open("a", encoding="utf-8") as fh:
        fh.write(json.dumps(rec, default=str) + "\n")
    return rec


# --------------------------------------------------------------------------- mDNS

def encode_labels(labels):
    return b"".join(bytes([len(l.encode())]) + l.encode() for l in labels) + b"\x00"


def rr(labels, rtype, rclass, ttl, rdata):
    return encode_labels(labels) + struct.pack("!HHIH", rtype, rclass, ttl, len(rdata)) + rdata


class Responder(threading.Thread):
    daemon = True

    def __init__(self, instance, port, ip, hostlabel, txt):
        super().__init__()
        self.instance, self.port, self.ip = instance, port, ip
        self.host = [hostlabel, "local"]
        self.inst_labels = [instance] + SERVICE
        self.txt = txt
        self.sock = None
        self.hits = 0

    def build_response(self):
        FLUSH = 0x8001
        srv = struct.pack("!HHH", 0, 0, self.port) + encode_labels(self.host)
        items = [f"{k}={v}".encode() for k, v in self.txt.items()]
        txt_rd = b"".join(bytes([len(i)]) + i for i in items) or b"\x00"
        recs = [
            rr(SERVICE, 12, 0x0001, 4500, encode_labels(self.inst_labels)),
            rr(self.inst_labels, 33, FLUSH, 120, srv),
            rr(self.inst_labels, 16, FLUSH, 4500, txt_rd),
            rr(self.host, 1, FLUSH, 120, socket.inet_aton(self.ip)),
        ]
        return struct.pack("!HHHHHH", 0, 0x8400, 0, 1, 0, len(recs) - 1) + b"".join(recs)

    def announce(self):
        try:
            self.sock.sendto(self.build_response(), (GROUP, MDNS_PORT))
        except OSError as exc:
            print(f"  announce failed: {exc}", flush=True)

    def run(self):
        self.sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM, socket.IPPROTO_UDP)
        self.sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        self.sock.bind(("", MDNS_PORT))
        try:
            self.sock.setsockopt(socket.IPPROTO_IP, socket.IP_ADD_MEMBERSHIP,
                                 socket.inet_aton(GROUP) + socket.inet_aton(self.ip))
        except OSError as exc:
            print(f"  group join failed: {exc}", flush=True)
        self.sock.setsockopt(socket.IPPROTO_IP, socket.IP_MULTICAST_IF, socket.inet_aton(self.ip))
        self.sock.setsockopt(socket.IPPROTO_IP, socket.IP_MULTICAST_TTL, 255)
        self.sock.settimeout(1.0)
        print(f"mDNS: {self.instance}._photosync._tcp.local -> "
              f"{'.'.join(self.host)}:{self.port} at {self.ip}  TXT={self.txt or '(empty)'}", flush=True)
        for _ in range(3):
            self.announce()
            time.sleep(0.4)

        last = time.time()
        wanted = {".".join(SERVICE), ".".join(self.inst_labels), ".".join(self.host)}
        while True:
            if time.time() - last > 20:
                self.announce()
                last = time.time()
            try:
                data, addr = self.sock.recvfrom(9000)
            except socket.timeout:
                continue
            except OSError:
                break
            msg = dnsparse.parse(data)
            if not msg or msg["is_response"]:
                continue
            asked = [q["name"] for q in msg["questions"]]
            if not any(a in wanted for a in asked):
                continue
            self.hits += 1
            print(f"[{datetime.datetime.now():%H:%M:%S}] mDNS {asked} from {addr[0]} -> answered",
                  flush=True)
            resp = self.build_response()
            for dest in ((GROUP, MDNS_PORT), addr):
                try:
                    self.sock.sendto(resp, dest)
                except OSError:
                    pass



# ------------------------------------------------------------------ /alive ladder

# The app polls /alive and ignores an answer it cannot make sense of. Rather than guess
# once, serve a different candidate on each poll and record which one it was; the poll
# that is followed by a *different* request is the one that satisfied it.
ALIVE_CANDIDATES = [
    ("empty-200", 200, "text/plain", b"", {}),
    ("ok-text", 200, "text/plain", b"OK", {}),
    ("one", 200, "text/plain", b"1", {}),
    ("json-status", 200, "application/json",
     b'{"status":"ok"}', {}),
    ("json-device", 200, "application/json",
     b'{"name":"FreeSync","version":"4.4.0","platform":"windows","id":"3f7a9c21b45e4d08"}', {}),
    ("server-header", 200, "text/plain", b"OK",
     {"Server": "PhotoSync Companion/4.4.0 (Windows)"}),
    ("plist", 200, "application/xml",
     b'<?xml version="1.0" encoding="UTF-8"?>\n'
     b'<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" '
     b'"http://www.apple.com/DTDs/PropertyList-1.0.dtd">\n'
     b'<plist version="1.0"><dict>'
     b'<key>name</key><string>FreeSync</string>'
     b'<key>version</key><string>4.4.0</string>'
     b'<key>platform</key><string>windows</string>'
     b'</dict></plist>', {}),
    ("xml-photosync", 200, "text/xml",
     b'<?xml version="1.0" encoding="UTF-8"?>\n'
     b'<photosync name="FreeSync" version="4.4.0" platform="windows"/>', {}),
    ("text-banner", 200, "text/plain", b"PhotoSync Companion 4.4.0", {}),
    ("alive-word", 200, "text/plain", b"alive", {}),
    ("json-alive-true", 200, "application/json", b'{"alive":true}', {}),
    ("no-content", 204, None, b"", {}),
]

_alive_lock = threading.Lock()
_alive_idx = 0
_last_alive = {"name": None}


def next_alive():
    global _alive_idx
    with _alive_lock:
        cand = ALIVE_CANDIDATES[_alive_idx % len(ALIVE_CANDIDATES)]
        _alive_idx += 1
    return cand


# --------------------------------------------------------------------------- TCP

def read_headers(sock, buf):
    while b"\r\n\r\n" not in buf:
        chunk = sock.recv(8192)
        if not chunk:
            break
        buf += chunk
    head, _, rest = buf.partition(b"\r\n\r\n")
    lines = head.split(b"\r\n")
    request_line = lines[0].decode("latin-1") if lines else ""
    headers = {}
    for line in lines[1:]:
        k, _, v = line.partition(b":")
        if k:
            headers[k.decode("latin-1").strip()] = v.decode("latin-1").strip()
    return request_line, headers, rest


def read_body(sock, headers, rest):
    te = headers.get("Transfer-Encoding", "").lower()
    if "chunked" in te:
        body = b""
        buf = rest
        while True:
            while b"\r\n" not in buf:
                chunk = sock.recv(8192)
                if not chunk:
                    return body
                buf += chunk
            line, _, buf = buf.partition(b"\r\n")
            try:
                size = int(line.split(b";")[0] or b"0", 16)
            except ValueError:
                return body
            if size == 0:
                return body
            while len(buf) < size + 2:
                chunk = sock.recv(8192)
                if not chunk:
                    return body + buf
                buf += chunk
            body += buf[:size]
            buf = buf[size + 2:]
    length = int(headers.get("Content-Length") or 0)
    body = rest
    while len(body) < length:
        chunk = sock.recv(min(65536, length - len(body)))
        if not chunk:
            break
        body += chunk
    return body


class Handler(socketserver.BaseRequestHandler):
    def handle(self):
        sock = self.request
        sock.settimeout(30)
        port = sock.getsockname()[1]
        peer = self.client_address[0]
        try:
            first = sock.recv(8192)
        except OSError:
            return
        if not first:
            return

        if first[:1] == b"\x16" and first[1:2] == b"\x03":
            print(f"\n[{datetime.datetime.now():%H:%M:%S}] *** TLS ClientHello on :{port} "
                  f"from {peer} ({len(first)} bytes) ***", flush=True)
            log_event("tls", port=port, peer=peer, head=first[:64].hex())
            return

        if HTTP_RE.match(first):
          try:
            while True:
                request_line, headers, rest = read_headers(sock, first)
                if not request_line:
                    return
                body = read_body(sock, headers, rest)
                n = next_seq()
                stamp = datetime.datetime.now()
                print(f"\n[{stamp:%H:%M:%S}] #{n} :{port} {request_line}  from {peer}", flush=True)
                for k, v in headers.items():
                    extra_note = ""
                    if k.lower().startswith("x-photosync-"):
                        try:
                            decoded = base64.b64decode(v + "=" * (-len(v) % 4))
                            text = decoded.decode("utf-8")
                            if text and text.isprintable():
                                extra_note = f"   [b64: {text}]"
                        except Exception:
                            pass
                    print(f"      {k}: {v}{extra_note}", flush=True)
                if body:
                    print(f"      body {len(body)} bytes, hex {body[:32].hex()} "
                          f"{body[:60].decode('utf-8', 'replace')!r}", flush=True)
                    LOG_DIR.mkdir(parents=True, exist_ok=True)
                    (LOG_DIR / f"{n:04d}-body.bin").write_bytes(body)
                log_event("http", port=port, peer=peer, request=request_line,
                          headers=headers, body_len=len(body))
                path = request_line.split(" ")[1] if " " in request_line else ""
                if path.startswith("/alive") and not LADDER:
                    payload = json.dumps(ALIVE_IDENTITY, indent=2,
                                         ensure_ascii=False).encode("utf-8")
                    label, status, ctype, extra = "identity", 200, "application/json", {}
                    print(f"      -> /alive identity {ALIVE_IDENTITY}", flush=True)
                elif LADDER and path.startswith("/alive"):
                    label, status, ctype, payload, extra = next_alive()
                    print(f"      -> serving alive candidate {label!r}", flush=True)
                    log_event("alive-candidate", candidate=label, status=status)
                    _last_alive["name"] = label
                else:
                    if _last_alive["name"] and not path.startswith("/alive"):
                        print(f"      *** ADVANCED past /alive after candidate "
                              f"{_last_alive['name']!r} ***", flush=True)
                        log_event("advanced", after_candidate=_last_alive["name"], path=path)
                        _last_alive["name"] = None
                    label, status, ctype, payload, extra = ("default", 200, "application/json",
                                                            b"{}", {})
                reason = {200: "OK", 204: "No Content"}.get(status, "OK")
                head = f"HTTP/1.1 {status} {reason}\r\n"
                if ctype:
                    head += f"Content-Type: {ctype}\r\n"
                for k, v in extra.items():
                    head += f"{k}: {v}\r\n"
                head += f"Content-Length: {len(payload)}\r\nConnection: keep-alive\r\n\r\n"
                sock.sendall(head.encode("latin-1") + payload)
                try:
                    first = sock.recv(8192)
                except OSError:
                    return
                if not first:
                    return
          except Exception as exc:
            print(f"      !! handler error: {exc!r}", flush=True)
            log_event("handler-error", peer=peer, port=port, error=repr(exc))
          return

        # Unknown framing: record it raw rather than guess.
        data = first
        try:
            while True:
                chunk = sock.recv(65536)
                if not chunk:
                    break
                data += chunk
        except OSError:
            pass
        n = next_seq()
        print(f"\n[{datetime.datetime.now():%H:%M:%S}] #{n} :{port} RAW {len(data)} bytes "
              f"from {peer}\n      hex {data[:64].hex()}\n"
              f"      txt {data[:80].decode('utf-8', 'replace')!r}", flush=True)
        LOG_DIR.mkdir(parents=True, exist_ok=True)
        (LOG_DIR / f"{n:04d}-raw.bin").write_bytes(data)
        log_event("raw", port=port, peer=peer, length=len(data), head=data[:64].hex())


class Server(socketserver.ThreadingTCPServer):
    allow_reuse_address = True
    daemon_threads = True


def guess_ip():
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    try:
        s.connect(("8.8.8.8", 80))
        return s.getsockname()[0]
    finally:
        s.close()


def main():
    for stream in (sys.stdout, sys.stderr):
        try:
            stream.reconfigure(encoding="utf-8", errors="replace")
        except (AttributeError, OSError):
            pass
    ap = argparse.ArgumentParser()
    ap.add_argument("--ports", default="35722,9000,8080")
    ap.add_argument("--advertise-port", type=int, default=35722)
    ap.add_argument("--name", default="FreeSync")
    ap.add_argument("--host", default="freesync")
    ap.add_argument("--ip", default=None)
    ap.add_argument("--txt", action="append", default=[], metavar="K=V")
    ap.add_argument("--seconds", type=float, default=0)
    ap.add_argument("--system", default="Windows")
    ap.add_argument("--devicetype", default="Computer")
    ap.add_argument("--ladder", action="store_true",
                    help="cycle candidate /alive responses to find the one the app accepts")
    args = ap.parse_args()

    global LADDER
    LADDER = args.ladder
    ALIVE_IDENTITY["system"] = args.system
    ALIVE_IDENTITY["devicetype"] = args.devicetype
    ALIVE_IDENTITY["servicename"] = args.name
    ip = args.ip or guess_ip()
    txt = dict(item.split("=", 1) for item in args.txt if "=" in item)
    ports = [int(p) for p in args.ports.split(",") if p.strip()]

    Responder(args.name, args.advertise_port, ip, args.host, txt).start()

    servers = []
    for port in ports:
        try:
            srv = Server(("0.0.0.0", port), Handler)
        except OSError as exc:
            print(f"  port {port} unavailable: {exc}", flush=True)
            continue
        threading.Thread(target=srv.serve_forever, daemon=True).start()
        servers.append(srv)
    print(f"TCP: logging on {ip} ports {[s.server_address[1] for s in servers]} "
          f"-> {LOG_DIR}/\nCtrl+C to stop\n", flush=True)

    end = time.time() + args.seconds if args.seconds else None
    try:
        while end is None or time.time() < end:
            time.sleep(1)
    except KeyboardInterrupt:
        pass
    print("\nstopped.", flush=True)


if __name__ == "__main__":
    main()
