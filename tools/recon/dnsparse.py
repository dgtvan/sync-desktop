"""Minimal DNS/mDNS message parser - enough to read queries and records off the wire."""
import struct

TYPES = {1: "A", 2: "NS", 5: "CNAME", 12: "PTR", 15: "MX", 16: "TXT",
         28: "AAAA", 33: "SRV", 47: "NSEC", 255: "ANY"}


def read_name(buf, off, depth=0):
    labels = []
    jumped_to = None
    while True:
        if off >= len(buf):
            break
        ln = buf[off]
        if ln == 0:
            off += 1
            break
        if ln & 0xC0 == 0xC0:
            if off + 1 >= len(buf) or depth > 10:
                off += 2
                break
            ptr = struct.unpack_from("!H", buf, off)[0] & 0x3FFF
            if jumped_to is None:
                jumped_to = off + 2
            sub, _ = read_name(buf, ptr, depth + 1)
            if sub:
                labels.append(sub)
            off += 2
            break
        off += 1
        labels.append(buf[off:off + ln].decode("utf-8", "replace"))
        off += ln
    return ".".join(labels), (jumped_to if jumped_to is not None else off)


def parse_txt(rd):
    out, i = {}, 0
    while i < len(rd):
        ln = rd[i]
        i += 1
        item = rd[i:i + ln].decode("utf-8", "replace")
        i += ln
        if "=" in item:
            k, v = item.split("=", 1)
            out[k] = v
        elif item:
            out[item] = ""
    return out


def parse(buf):
    if len(buf) < 12:
        return None
    tid, flags, qd, an, ns, ar = struct.unpack_from("!HHHHHH", buf, 0)
    off = 12
    msg = {"id": tid, "flags": flags, "is_response": bool(flags & 0x8000),
           "questions": [], "records": []}
    try:
        for _ in range(qd):
            name, off = read_name(buf, off)
            qtype, qclass = struct.unpack_from("!HH", buf, off)
            off += 4
            msg["questions"].append({"name": name, "type": TYPES.get(qtype, str(qtype)),
                                     "unicast": bool(qclass & 0x8000)})
        for section, count in (("answer", an), ("authority", ns), ("additional", ar)):
            for _ in range(count):
                name, off = read_name(buf, off)
                rtype, rclass, ttl, rdlen = struct.unpack_from("!HHIH", buf, off)
                off += 10
                rd = buf[off:off + rdlen]
                rec = {"section": section, "name": name,
                       "type": TYPES.get(rtype, str(rtype)), "ttl": ttl}
                if rtype == 12:
                    rec["target"], _ = read_name(buf, off)
                elif rtype == 33:
                    prio, weight, port = struct.unpack_from("!HHH", buf, off)
                    tgt, _ = read_name(buf, off + 6)
                    rec.update(port=port, target=tgt, priority=prio, weight=weight)
                elif rtype == 16:
                    rec["txt"] = parse_txt(rd)
                elif rtype == 1 and rdlen == 4:
                    rec["addr"] = ".".join(str(b) for b in rd)
                elif rtype == 28 and rdlen == 16:
                    rec["addr"] = ":".join(rd[i:i + 2].hex() for i in range(0, 16, 2))
                off += rdlen
                msg["records"].append(rec)
    except (struct.error, IndexError) as exc:
        msg["parse_error"] = repr(exc)
    return msg
