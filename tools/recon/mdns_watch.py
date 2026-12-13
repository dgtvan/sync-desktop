"""Combined mDNS watcher: repeatedly browses for given service types, logs every
message seen to JSONL, and prints a live view of anything PhotoSync-related.

Usage: python mdns_watch.py <seconds> <out.jsonl> [name ...]
"""
import json
import pathlib
import socket
import struct
import sys
import time

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import dnsparse

GROUP, PORT = "224.0.0.251", 5353
HILITE = ("photo", "sync", "touchbyte", "psync")


def encode_name(name):
    out = b""
    for label in name.rstrip(".").split("."):
        out += bytes([len(label)]) + label.encode()
    return out + b"\x00"


def build_query(names, qtype=12):
    body = b"".join(encode_name(n) + struct.pack("!HH", qtype, 0x0001) for n in names)
    return struct.pack("!HHHHHH", 0, 0, len(names), 0, 0, 0) + body


def local_ips():
    ips = []
    try:
        for info in socket.getaddrinfo(socket.gethostname(), None, socket.AF_INET):
            if info[4][0] not in ips:
                ips.append(info[4][0])
    except OSError:
        pass
    return ips


def describe(r):
    extra = {k: v for k, v in r.items() if k in ("target", "port", "addr", "txt")}
    return f"{r['type']:>4}  {r['name']}  {extra}"


def main():
    duration = float(sys.argv[1])
    out_path = sys.argv[2]
    names = sys.argv[3:] or ["_photosync._tcp.local", "_services._dns-sd._udp.local"]

    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM, socket.IPPROTO_UDP)
    sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    sock.bind(("", PORT))
    for ip in local_ips() + ["0.0.0.0"]:
        try:
            sock.setsockopt(socket.IPPROTO_IP, socket.IP_ADD_MEMBERSHIP,
                            socket.inet_aton(GROUP) + socket.inet_aton(ip))
        except OSError:
            pass
    sock.setsockopt(socket.IPPROTO_IP, socket.IP_MULTICAST_TTL, 255)
    sock.settimeout(0.5)

    query = build_query(names)
    print(f"watching {names}\nlogging to {out_path} for {duration:.0f}s", flush=True)

    end, next_send = time.time() + duration, 0.0
    seen, count = set(), 0
    with open(out_path, "w", encoding="utf-8") as fh:
        while time.time() < end:
            if time.time() >= next_send:
                for ip in local_ips():
                    try:
                        sock.setsockopt(socket.IPPROTO_IP, socket.IP_MULTICAST_IF,
                                        socket.inet_aton(ip))
                        sock.sendto(query, (GROUP, PORT))
                    except OSError:
                        pass
                next_send = time.time() + 5
            try:
                data, addr = sock.recvfrom(9000)
            except socket.timeout:
                continue
            msg = dnsparse.parse(data)
            if not msg:
                continue
            count += 1
            fh.write(json.dumps({"t": round(time.time(), 3), "src": addr[0],
                                 "hex": data.hex(), **msg}) + "\n")
            fh.flush()
            allnames = [q["name"] for q in msg["questions"]] + [r["name"] for r in msg["records"]]
            if not any(any(h in n.lower() for h in HILITE) for n in allnames):
                continue
            key = (addr[0], msg["is_response"], tuple(sorted(allnames)),
                   tuple(sorted(str(r.get("txt", "")) + str(r.get("port", "")) for r in msg["records"])))
            if key in seen:
                continue
            seen.add(key)
            stamp = time.strftime("%H:%M:%S")
            kind = "RESPONSE" if msg["is_response"] else "QUERY"
            print(f"\n[{stamp}] {kind} from {addr[0]}", flush=True)
            for q in msg["questions"]:
                print(f"      ask {q['type']:>4}  {q['name']}", flush=True)
            for r in msg["records"]:
                print(f"      rec {describe(r)}", flush=True)
    print(f"\ndone: {count} messages, {len(seen)} distinct photosync-related events", flush=True)


if __name__ == "__main__":
    main()
