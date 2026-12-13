"""Active mDNS prober: sends PTR queries and prints the responses.

`_services._dns-sd._udp.local` enumerates every service type advertised on the LAN,
which is how we find PhotoSync's own service type without guessing.

Usage: python mdns_query.py [seconds] [name ...]
"""
import pathlib
import socket
import struct
import sys
import time

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import dnsparse

GROUP, PORT = "224.0.0.251", 5353
META = "_services._dns-sd._udp.local"


def encode_name(name):
    out = b""
    for label in name.rstrip(".").split("."):
        out += bytes([len(label)]) + label.encode()
    return out + b"\x00"


def build_query(names, qtype=12):
    body = b""
    for n in names:
        body += encode_name(n) + struct.pack("!HH", qtype, 0x0001)
    return struct.pack("!HHHHHH", 0, 0, len(names), 0, 0, 0) + body


def local_ips():
    ips = []
    try:
        for info in socket.getaddrinfo(socket.gethostname(), None, socket.AF_INET):
            ip = info[4][0]
            if ip not in ips:
                ips.append(ip)
    except OSError:
        pass
    return ips


def main():
    duration = float(sys.argv[1]) if len(sys.argv) > 1 else 20.0
    names = sys.argv[2:] or [META]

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
    print(f"querying {names} for {duration:.0f}s\n", flush=True)

    end = time.time() + duration
    next_send = 0.0
    types, instances = set(), {}
    while time.time() < end:
        if time.time() >= next_send:
            for ip in local_ips():
                try:
                    sock.setsockopt(socket.IPPROTO_IP, socket.IP_MULTICAST_IF,
                                    socket.inet_aton(ip))
                    sock.sendto(query, (GROUP, PORT))
                except OSError as exc:
                    print(f"  send via {ip}: {exc}", flush=True)
            next_send = time.time() + 5
        try:
            data, addr = sock.recvfrom(9000)
        except socket.timeout:
            continue
        msg = dnsparse.parse(data)
        if not msg or not msg["is_response"]:
            continue
        for r in msg["records"]:
            if r["type"] == "PTR" and r["name"] == META:
                if r.get("target") not in types:
                    types.add(r.get("target"))
                    print(f"  service type: {r['target']}   (from {addr[0]})", flush=True)
            elif r["type"] == "PTR":
                instances.setdefault(r["name"], set()).add(r.get("target", "?"))
            elif r["type"] == "SRV":
                print(f"  SRV {r['name']} -> {r.get('target')}:{r.get('port')}", flush=True)
            elif r["type"] == "TXT" and r.get("txt"):
                print(f"  TXT {r['name']} {r['txt']}", flush=True)

    print("\n--- service types seen ---", flush=True)
    for t in sorted(types):
        print(f"  {t}", flush=True)
    print("--- instances seen ---", flush=True)
    for k, v in sorted(instances.items()):
        print(f"  {k} -> {sorted(v)}", flush=True)


if __name__ == "__main__":
    main()
