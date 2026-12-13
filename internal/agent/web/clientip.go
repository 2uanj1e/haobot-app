package web

import (
	"fmt"
	"net"
	"net/http"
	"strings"
)

// TrustedProxies lists peers allowed to supply client IP headers.
type TrustedProxies []*net.IPNet

// ParseTrustedProxies accepts a comma-separated list of IP addresses or networks.
func ParseTrustedProxies(value string) (TrustedProxies, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}
	var proxies TrustedProxies
	for _, entry := range strings.Split(value, ",") {
		entry = strings.TrimSpace(entry)
		if ip := net.ParseIP(entry); ip != nil {
			if v4 := ip.To4(); v4 != nil {
				ip = v4
			}
			bits := len(ip) * 8
			proxies = append(proxies, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
			continue
		}
		_, network, err := net.ParseCIDR(entry)
		if err != nil {
			return nil, fmt.Errorf("-trusted-proxy 中的 %q 不是有效的 IP 或 CIDR", entry)
		}
		proxies = append(proxies, network)
	}
	return proxies, nil
}

func (proxies TrustedProxies) contains(ip net.IP) bool {
	for _, network := range proxies {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

func (s *Server) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if len(s.TrustedProxies) == 0 || !s.TrustedProxies.contains(net.ParseIP(host)) {
		return host
	}
	if values := r.Header.Values("X-Real-IP"); len(values) == 1 {
		if ip := net.ParseIP(strings.TrimSpace(values[0])); ip != nil {
			return ip.String()
		}
	}
	// A proxy appends its peer to XFF. Walk backwards across all field lines.
	lines := r.Header.Values("X-Forwarded-For")
	for i := len(lines) - 1; i >= 0; i-- {
		hops := strings.Split(lines[i], ",")
		for j := len(hops) - 1; j >= 0; j-- {
			ip := net.ParseIP(strings.TrimSpace(hops[j]))
			if ip != nil && !s.TrustedProxies.contains(ip) {
				return ip.String()
			}
		}
	}
	return host
}
