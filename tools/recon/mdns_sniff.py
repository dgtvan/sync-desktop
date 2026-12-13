"""Passive mDNS sniffer: logs every multicast DNS message seen on this LAN.

Run it, then open PhotoSync on the phone and go to the transfer screen. The phone
broadcasts PTR queries naming exactly the service type it browses for.

Usage: python -I mdns_sniff.py [seconds] [out.jsonl]
"""
import json
import socket
import struct
import pathlib
import sys
import time

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import dnsparse

GROUP = "224.0.0.251"
PORT = 5353
HILITE = ("photo", "sync", "touchbyte", "psync")


def local_ips():
    ips = set()
    try:
        for info in socket.getaddrinfo(socket.gethostname(), None, socket.AF_INET):
            ips.add(info[4][0])
    except OSError:
        pass
    ips.add("0.0.0.0")
    return sorted(ips)


def main():
    duration = float(sys.argv[1]) if len(sys.argv) > 1 else 120.0
    out_path = sys.argv[2] if len(sys.argv) > 2 else "mdns.jsonl"

    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM, socket.IPPROTO_UDP)
    sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    try:
        sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEPORT, 1)
    except (AttributeError, OSError):
        pass
    sock.bind(("", PORT))
    joined = []
    for ip in local_ips():
        try:
            sock.setsockopt(socket.IPPROTO_IP, socket.IP_ADD_MEMBERSHIP,
                            socket.inet_aton(GROUP) + socket.inet_aton(ip))
            joined.append(ip)
        except OSError as exc:
            print(f"  join via {ip} failed: {exc}", flush=True)
    print(f"listening on {GROUP}:{PORT}, joined via {joined}", flush=True)
    print(f"logging to {out_path} for {duration:.0f}s - open PhotoSync on the phone now\n", flush=True)

    sock.settimeout(1.0)
    end = time.time() + duration
    seen_types, count = set(), 0
    with open(out_path, "w", encoding="utf-8") as fh:
        while time.time() < end:
            try:
                data, addr = sock.recvfrom(9000)
            except socket.timeout:
                continue
            except OSError as exc:
                print(f"recv error: {exc}", flush=True)
                break
            msg = dnsparse.parse(data)
            if not msg:
                continue
            count += 1
            rec = {"t": round(time.time(), 3), "src": addr[0], "hex": data.hex(), **msg}
            fh.write(json.dumps(rec) + "\n")
            fh.flush()

            names = [q["name"] for q in msg["questions"]] + [r["name"] for r in msg["records"]]
            interesting = any(any(h in n.lower() for h in HILITE) for n in names)
            for q in msg["questions"]:
                if q["name"].startswith("_"):
                    seen_types.add(q["name"])
            if interesting:
                print(f"[{time.strftime('%H:%M:%S')}] *** {addr[0]} "
                      f"{'response' if msg['is_response'] else 'query'}", flush=True)
                for q in msg["questions"]:
                    print(f"      Q {q['type']:>4}  {q['name']}", flush=True)
                for r in msg["records"]:
                    extra = {k: v for k, v in r.items()
                             if k in ("target", "port", "addr", "txt")}
                    print(f"      R {r['type']:>4}  {r['name']}  {extra}", flush=True)
                print(flush=True)

    print(f"\n{count} messages captured. Service types queried:", flush=True)
    for t in sorted(seen_types):
        print(f"  {t}", flush=True)


if __name__ == "__main__":
    main()
