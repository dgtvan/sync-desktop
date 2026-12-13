// Package mdnsd publishes a _photosync._tcp service over multicast DNS so the
// mobile app lists this computer as a transfer target. It speaks just enough of
// mDNS for that purpose and carries no dependencies.
package mdnsd

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/net/ipv4"
)

const (
	mdnsAddr = "224.0.0.251"
	mdnsPort = 5353

	typePTR = 12
	typeTXT = 16
	typeSRV = 33
	typeA   = 1

	classIN    = 0x0001
	classFlush = 0x8001 // cache-flush bit, expected on unique records
)

var serviceLabels = []string{"_photosync", "_tcp", "local"}

// Responder announces one service instance and answers queries for it.
type Responder struct {
	instance string
	hostname string
	port     int
	ip       net.IP

	mu      sync.RWMutex
	conn    *net.UDPConn
	packet  *ipv4.PacketConn
	iface   *net.Interface
	stop    chan struct{}
	stopped sync.Once
}

// New creates a responder for the given instance name and port.
func New(instance, hostname string, port int, ip net.IP) *Responder {
	return &Responder{
		instance: instance,
		hostname: hostname,
		port:     port,
		ip:       ip.To4(),
		stop:     make(chan struct{}),
	}
}

// Start joins the multicast group and begins announcing.
//
// The socket is built by hand rather than with net.ListenMulticastUDP: that helper
// picks the interface for *receiving* only, so on Windows the replies go out of
// whichever interface the routing table prefers and the phone never sees them.
func (r *Responder) Start() error {
	if r.ip == nil {
		return fmt.Errorf("mdnsd: an IPv4 address is required")
	}
	iface, err := interfaceFor(r.ip)
	if err != nil {
		return err
	}

	lc := net.ListenConfig{
		Control: func(_, _ string, c syscall.RawConn) error {
			var optErr error
			if err := c.Control(func(fd uintptr) { optErr = setReuseAddr(fd) }); err != nil {
				return err
			}
			return optErr
		},
	}
	pc, err := lc.ListenPacket(context.Background(), "udp4", fmt.Sprintf(":%d", mdnsPort))
	if err != nil {
		return fmt.Errorf("mdnsd: listen: %w", err)
	}
	conn, ok := pc.(*net.UDPConn)
	if !ok {
		_ = pc.Close()
		return fmt.Errorf("mdnsd: unexpected socket type %T", pc)
	}

	group := &net.UDPAddr{IP: net.ParseIP(mdnsAddr), Port: mdnsPort}
	p := ipv4.NewPacketConn(conn)
	if err := p.JoinGroup(iface, group); err != nil {
		_ = conn.Close()
		return fmt.Errorf("mdnsd: join group on %s: %w", iface.Name, err)
	}
	// Send on the interface the phone can actually reach us on.
	if err := p.SetMulticastInterface(iface); err != nil {
		_ = conn.Close()
		return fmt.Errorf("mdnsd: set multicast interface: %w", err)
	}
	_ = p.SetMulticastTTL(255)
	_ = p.SetMulticastLoopback(true)
	_ = conn.SetReadBuffer(65536)

	r.mu.Lock()
	r.conn = conn
	r.packet = p
	r.iface = iface
	r.mu.Unlock()

	go r.serve(conn)
	go r.announceLoop()
	return nil
}

// Stop sends a goodbye packet and releases the socket.
func (r *Responder) Stop() {
	r.stopped.Do(func() {
		close(r.stop)
		r.mu.RLock()
		conn := r.conn
		r.mu.RUnlock()
		if conn == nil {
			return
		}
		// TTL 0 tells listeners to drop us immediately rather than time us out.
		_, _ = conn.WriteToUDP(r.buildResponse(0),
			&net.UDPAddr{IP: net.ParseIP(mdnsAddr), Port: mdnsPort})
		r.mu.RLock()
		p, iface := r.packet, r.iface
		r.mu.RUnlock()
		if p != nil && iface != nil {
			_ = p.LeaveGroup(iface, &net.UDPAddr{IP: net.ParseIP(mdnsAddr), Port: mdnsPort})
		}
		_ = conn.Close()
	})
}

func (r *Responder) announceLoop() {
	// A few quick announcements on start, then a slow refresh.
	for i := 0; i < 3; i++ {
		r.announce()
		select {
		case <-time.After(400 * time.Millisecond):
		case <-r.stop:
			return
		}
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			r.announce()
		case <-r.stop:
			return
		}
	}
}

func (r *Responder) announce() {
	r.mu.RLock()
	conn := r.conn
	r.mu.RUnlock()
	if conn == nil {
		return
	}
	_, _ = conn.WriteToUDP(r.buildResponse(120),
		&net.UDPAddr{IP: net.ParseIP(mdnsAddr), Port: mdnsPort})
}

func (r *Responder) serve(conn *net.UDPConn) {
	buf := make([]byte, 9000)
	wanted := map[string]bool{
		strings.Join(serviceLabels, "."):                  true,
		strings.Join(r.instanceLabels(), "."):             true,
		strings.Join([]string{r.hostname, "local"}, "."):  true,
	}
	for {
		select {
		case <-r.stop:
			return
		default:
		}
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-r.stop:
				return
			default:
			}
			continue
		}
		names, isResponse := parseQuestions(buf[:n])
		if isResponse {
			continue
		}
		match := false
		for _, name := range names {
			if wanted[strings.ToLower(name)] {
				match = true
				break
			}
		}
		if !match {
			continue
		}
		resp := r.buildResponse(120)
		_, _ = conn.WriteToUDP(resp, &net.UDPAddr{IP: net.ParseIP(mdnsAddr), Port: mdnsPort})
		// Also answer the asker directly, which some clients prefer.
		_, _ = conn.WriteToUDP(resp, src)
	}
}

func (r *Responder) instanceLabels() []string {
	return append([]string{r.instance}, serviceLabels...)
}

// buildResponse assembles PTR + SRV + TXT + A for this instance.
func (r *Responder) buildResponse(ttl uint32) []byte {
	inst := r.instanceLabels()
	host := []string{r.hostname, "local"}

	srv := make([]byte, 6)
	binary.BigEndian.PutUint16(srv[0:], 0) // priority
	binary.BigEndian.PutUint16(srv[2:], 0) // weight
	binary.BigEndian.PutUint16(srv[4:], uint16(r.port))
	srv = append(srv, encodeLabels(host)...)

	// The app does not require TXT contents, but an empty record must still exist.
	txt := []byte{0}

	var body []byte
	body = append(body, record(serviceLabels, typePTR, classIN, ttl, encodeLabels(inst))...)
	body = append(body, record(inst, typeSRV, classFlush, ttl, srv)...)
	body = append(body, record(inst, typeTXT, classFlush, ttl, txt)...)
	body = append(body, record(host, typeA, classFlush, ttl, r.ip)...)

	header := make([]byte, 12)
	binary.BigEndian.PutUint16(header[0:], 0)      // transaction id
	binary.BigEndian.PutUint16(header[2:], 0x8400) // response, authoritative
	binary.BigEndian.PutUint16(header[4:], 0)      // questions
	binary.BigEndian.PutUint16(header[6:], 1)      // answers: the PTR
	binary.BigEndian.PutUint16(header[8:], 0)      // authority
	binary.BigEndian.PutUint16(header[10:], 3)     // additional: SRV, TXT, A
	return append(header, body...)
}

func record(labels []string, rtype, rclass uint16, ttl uint32, rdata []byte) []byte {
	out := encodeLabels(labels)
	tail := make([]byte, 10)
	binary.BigEndian.PutUint16(tail[0:], rtype)
	binary.BigEndian.PutUint16(tail[2:], rclass)
	binary.BigEndian.PutUint32(tail[4:], ttl)
	binary.BigEndian.PutUint16(tail[8:], uint16(len(rdata)))
	return append(append(out, tail...), rdata...)
}

func encodeLabels(labels []string) []byte {
	var out []byte
	for _, l := range labels {
		b := []byte(l)
		if len(b) > 63 {
			b = b[:63]
		}
		out = append(out, byte(len(b)))
		out = append(out, b...)
	}
	return append(out, 0)
}

// parseQuestions pulls the question names out of a DNS message.
func parseQuestions(msg []byte) (names []string, isResponse bool) {
	if len(msg) < 12 {
		return nil, false
	}
	flags := binary.BigEndian.Uint16(msg[2:])
	if flags&0x8000 != 0 {
		return nil, true
	}
	count := int(binary.BigEndian.Uint16(msg[4:]))
	off := 12
	for i := 0; i < count; i++ {
		name, next, err := readName(msg, off, 0)
		if err != nil {
			return names, false
		}
		off = next + 4 // skip qtype and qclass
		if off > len(msg) {
			return names, false
		}
		names = append(names, name)
	}
	return names, false
}

func readName(msg []byte, off, depth int) (string, int, error) {
	if depth > 10 {
		return "", off, fmt.Errorf("compression loop")
	}
	var parts []string
	for {
		if off >= len(msg) {
			return "", off, fmt.Errorf("truncated name")
		}
		l := int(msg[off])
		if l == 0 {
			return strings.Join(parts, "."), off + 1, nil
		}
		if l&0xC0 == 0xC0 {
			if off+1 >= len(msg) {
				return "", off, fmt.Errorf("truncated pointer")
			}
			ptr := int(binary.BigEndian.Uint16(msg[off:]) & 0x3FFF)
			sub, _, err := readName(msg, ptr, depth+1)
			if err != nil {
				return "", off, err
			}
			parts = append(parts, sub)
			return strings.Join(parts, "."), off + 2, nil
		}
		off++
		if off+l > len(msg) {
			return "", off, fmt.Errorf("truncated label")
		}
		parts = append(parts, string(msg[off:off+l]))
		off += l
	}
}

// interfaceFor finds the interface that owns the given address.
func interfaceFor(ip net.IP) (*net.Interface, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	for i := range ifaces {
		addrs, err := ifaces[i].Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			if n, ok := addr.(*net.IPNet); ok && n.IP.Equal(ip) {
				return &ifaces[i], nil
			}
		}
	}
	return nil, fmt.Errorf("mdnsd: no interface holds %s", ip)
}

// OutboundIP reports the address other devices on the LAN would reach us on.
func OutboundIP() (net.IP, error) {
	conn, err := net.Dial("udp4", "8.8.8.8:80")
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	return conn.LocalAddr().(*net.UDPAddr).IP, nil
}

// SanitizeHost turns a device name into something usable as a DNS label.
func SanitizeHost(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == ' ' || r == '_':
			b.WriteRune('-')
		}
	}
	host := strings.Trim(b.String(), "-")
	if host == "" {
		host = "photosyncbutfree"
	}
	if len(host) > 40 {
		host = host[:40]
	}
	return host
}
