package proxy

import (
	"crypto/tls"
	"io"
	"net"
	"net/netip"
	"strings"
	"time"
)

// peekConn replays a single peeked byte before reading from the underlying net.Conn.
type peekConn struct {
	net.Conn
	peeked byte
	used   bool
}

func (p *peekConn) Read(b []byte) (int, error) {
	if !p.used && len(b) > 0 {
		b[0] = p.peeked
		p.used = true
		return 1, nil
	}
	return p.Conn.Read(b)
}

// detectAndWrapTTS inspects the first byte on a TTS (TCP+TLS mixed) listener.
// If the client initiates a TLS handshake (record type 0x16), it upgrades transparently to TLS
// and completes the TLS handshake immediately under a bounded deadline.
func detectAndWrapTTS(raw net.Conn, getCert func(*tls.ClientHelloInfo) (*tls.Certificate, error)) (net.Conn, string, error) {
	_ = raw.SetReadDeadline(time.Now().Add(8 * time.Second))
	var first [1]byte
	if _, err := io.ReadFull(raw, first[:]); err != nil {
		return nil, "", err
	}
	_ = raw.SetReadDeadline(time.Time{})

	pc := &peekConn{Conn: raw, peeked: first[0]}
	if first[0] == 0x16 {
		tlsCfg := &tls.Config{
			GetCertificate: getCert,
			MinVersion:     tls.VersionTLS12,
		}
		tc := tls.Server(pc, tlsCfg)
		_ = tc.SetDeadline(time.Now().Add(10 * time.Second))
		if err := tc.Handshake(); err != nil {
			_ = tc.Close()
			return nil, "", err
		}
		_ = tc.SetDeadline(time.Time{})
		return tc, "tls", nil
	}
	return pc, "tcp", nil
}

// checkIPAccess evaluates optional comma-separated allow/deny IP or CIDR lists (fail-closed on parse error).
func checkIPAccess(remoteAddr, allowCSV, denyCSV string) bool {
	allowCSV = strings.TrimSpace(allowCSV)
	denyCSV = strings.TrimSpace(denyCSV)
	if allowCSV == "" && denyCSV == "" {
		return true
	}
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	host = strings.TrimSpace(host)
	// Strip IPv6 zone identifier if present (e.g. fe80::1%eth0)
	if z := strings.IndexByte(host, '%'); z >= 0 {
		host = host[:z]
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		// Fail-closed when ACL is configured and peer IP cannot be parsed.
		return false
	}
	addr = addr.Unmap()

	matchAny := func(csv string) bool {
		for _, item := range strings.Split(csv, ",") {
			item = strings.TrimSpace(item)
			if item == "" {
				continue
			}
			if strings.Contains(item, "/") {
				if pfx, err := netip.ParsePrefix(item); err == nil && pfx.Contains(addr) {
					return true
				}
			} else if target, err := netip.ParseAddr(item); err == nil && target.Unmap() == addr {
				return true
			}
		}
		return false
	}

	if denyCSV != "" && matchAny(denyCSV) {
		return false
	}
	if allowCSV != "" && !matchAny(allowCSV) {
		return false
	}
	return true
}
