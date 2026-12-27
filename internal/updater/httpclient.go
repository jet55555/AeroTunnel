package updater

import (
	"context"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

// DefaultDNSServers is the default resolver order for updater HTTP requests.
// Alibaba Cloud public DNS is used first; if it is unreachable the dialer falls
// back to the operating system resolver. Override with AEROTUNNEL_DNS
// (comma-separated IP[:port]) or set AEROTUNNEL_DNS=system to disable.
var DefaultDNSServers = []string{"223.5.5.5:53", "223.6.6.6:53"}

func updaterDNSServers() []string {
	raw := strings.TrimSpace(os.Getenv("AEROTUNNEL_DNS"))
	if raw == "" {
		return append([]string(nil), DefaultDNSServers...)
	}
	if strings.EqualFold(raw, "system") || strings.EqualFold(raw, "off") || strings.EqualFold(raw, "none") {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if _, _, err := net.SplitHostPort(part); err != nil {
			part = net.JoinHostPort(part, "53")
		}
		out = append(out, part)
	}
	if len(out) == 0 {
		return append([]string(nil), DefaultDNSServers...)
	}
	return out
}

func newPreferredResolver() *net.Resolver {
	servers := updaterDNSServers()
	if len(servers) == 0 {
		return nil
	}
	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var lastErr error
			for _, srv := range servers {
				d := net.Dialer{Timeout: 1500 * time.Millisecond}
				conn, err := d.DialContext(ctx, network, srv)
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			if lastErr == nil {
				lastErr = context.DeadlineExceeded
			}
			return nil, lastErr
		},
	}
}

// newDefaultHTTPClient builds the updater HTTP client. Hostnames are resolved
// through the preferred DNS servers (AliDNS by default) and fall back to the
// system resolver when that lookup fails.
func newDefaultHTTPClient() *http.Client {
	var tr *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		tr = base.Clone()
	} else {
		tr = &http.Transport{Proxy: http.ProxyFromEnvironment}
	}
	resolver := newPreferredResolver()
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if resolver != nil {
			host, port, err := net.SplitHostPort(addr)
			if err == nil && net.ParseIP(host) == nil {
				lookupCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
				ips, lookupErr := resolver.LookupHost(lookupCtx, host)
				cancel()
				if lookupErr != nil || len(ips) == 0 {
					ips, lookupErr = net.DefaultResolver.LookupHost(ctx, host)
				}
				if lookupErr != nil {
					return nil, lookupErr
				}
				var lastErr error
				for _, ip := range ips {
					c, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip, port))
					if dialErr == nil {
						return c, nil
					}
					lastErr = dialErr
				}
				if lastErr != nil {
					return nil, lastErr
				}
			}
		}
		return dialer.DialContext(ctx, network, addr)
	}
	return &http.Client{Transport: tr}
}
