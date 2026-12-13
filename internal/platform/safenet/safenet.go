package safenet

import (
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

var (
	ErrForbiddenNetwork  = errors.New("safenet: non-tcp network forbidden")
	ErrForbiddenPort     = errors.New("safenet: destination port not in allowlist")
	ErrSSRFBlockedIP     = errors.New("safenet: destination IP blocked by SSRF policy")
	ErrRedirectForbidden = errors.New("safenet: HTTP 3xx redirects are strictly forbidden")
)

var blockedPrefixes = mustParsePrefixes([]string{
	// IPv4: unspecified, RFC1918 private, CGNAT (100.64.0.0/10 incl. Alibaba Cloud metadata 100.100.100.200),
	// loopback, link-local / cloud metadata (169.254.169.254), IETF protocol, TEST-NETs, benchmark, multicast, reserved.
	"0.0.0.0/8",
	"10.0.0.0/8",
	"100.64.0.0/10",
	"127.0.0.0/8",
	"169.254.0.0/16",
	"172.16.0.0/12",
	"192.0.0.0/24",
	"192.0.2.0/24",
	"192.88.99.0/24",
	"192.168.0.0/16",
	"198.18.0.0/15",
	"198.51.100.0/24",
	"203.0.113.0/24",
	"224.0.0.0/4",
	"240.0.0.0/4",
	// IPv6: unspecified, loopback, NAT64, Teredo, documentation, 6to4, ULA private, link-local, multicast.
	"::/128",
	"::1/128",
	"64:ff9b::/96",
	"64:ff9b:1::/48",
	"100::/64",
	"2001::/32",
	"2001:2::/48",
	"2001:db8::/32",
	"2002::/16",
	"fc00::/7",
	"fe80::/10",
	"ff00::/8",
})

func mustParsePrefixes(cidrs []string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, raw := range cidrs {
		out = append(out, netip.MustParsePrefix(raw))
	}
	return out
}

// ClientOptions configures NewSafeHTTPClient per D01 §6.1.3.
type ClientOptions struct {
	Timeout          time.Duration
	AllowedPorts     []uint16       // Defaults to [443, 8443] when empty.
	AdminAllowCIDRs  []netip.Prefix // Only allowed in --mode=local when explicitly configured; must be empty in --mode=saas.
	DisableKeepAlive bool
}

// ValidateTargetAddrPort enforces kernel connect-time SSRF rules on resolved (network, ip:port).
func ValidateTargetAddrPort(network, address string, allowedPorts []uint16, adminAllowCIDRs []netip.Prefix) error {
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return ErrForbiddenNetwork
	}
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return ErrSSRFBlockedIP
	}
	if len(allowedPorts) == 0 {
		allowedPorts = []uint16{443, 8443}
	}
	portAllowed := false
	for _, p := range allowedPorts {
		if ap.Port() == p {
			portAllowed = true
			break
		}
	}
	if !portAllowed {
		return ErrForbiddenPort
	}

	// Unmap strips ::ffff: IPv4-mapped IPv6 prefixes before checking CIDR allow/deny lists.
	ip := ap.Addr().Unmap()
	if !ip.IsValid() {
		return ErrSSRFBlockedIP
	}
	for _, allow := range adminAllowCIDRs {
		if allow.Contains(ip) {
			return nil
		}
	}
	if ip.IsLoopback() || ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() {
		return ErrSSRFBlockedIP
	}
	for _, blocked := range blockedPrefixes {
		if blocked.Contains(ip) {
			return ErrSSRFBlockedIP
		}
	}
	return nil
}

// NewSafeHTTPClient builds a zero-TOCTOU outbound HTTP client immune to DNS rebinding,
// HTTP_PROXY environment leakage, IPv4-mapped IPv6 bypasses, and 3xx open redirect trampolines.
func NewSafeHTTPClient(opts ClientOptions) *http.Client {
	if opts.Timeout <= 0 {
		opts.Timeout = 5 * time.Second
	}
	allowedPorts := opts.AllowedPorts
	if len(allowedPorts) == 0 {
		allowedPorts = []uint16{443, 8443}
	}

	dialer := &net.Dialer{
		Timeout:   min(3*time.Second, opts.Timeout),
		KeepAlive: -1,
		Control: func(network, address string, _ syscall.RawConn) error {
			return ValidateTargetAddrPort(network, address, allowedPorts, opts.AdminAllowCIDRs)
		},
	}

	tr := &http.Transport{
		Proxy:                 nil, // Explicitly ignore HTTP_PROXY / HTTPS_PROXY / ALL_PROXY env vars.
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   3 * time.Second,
		ResponseHeaderTimeout: opts.Timeout,
		DisableKeepAlives:     opts.DisableKeepAlive,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
	}
	return &http.Client{
		Transport: tr,
		Timeout:   opts.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return ErrRedirectForbidden // Strictly block all HTTP 3xx redirects.
		},
	}
}
