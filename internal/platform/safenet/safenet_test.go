package safenet

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"testing"
	"time"
)

func TestValidateTargetAddrPortSSRFMatrix(t *testing.T) {
	blockedCases := []struct {
		name    string
		network string
		addr    string
		wantErr error
	}{
		{"udp_forbidden", "udp", "8.8.8.8:443", ErrForbiddenNetwork},
		{"disallowed_port_80", "tcp", "93.184.216.34:80", ErrForbiddenPort},
		{"disallowed_port_6379", "tcp", "127.0.0.1:6379", ErrForbiddenPort},
		{"ipv4_loopback", "tcp4", "127.0.0.1:443", ErrSSRFBlockedIP},
		{"ipv4_unspecified", "tcp4", "0.0.0.0:443", ErrSSRFBlockedIP},
		{"rfc1918_10", "tcp4", "10.24.0.8:443", ErrSSRFBlockedIP},
		{"rfc1918_172_16", "tcp4", "172.20.10.2:443", ErrSSRFBlockedIP},
		{"rfc1918_192_168", "tcp4", "192.168.1.254:443", ErrSSRFBlockedIP},
		{"cgnat_100_64", "tcp4", "100.64.0.1:443", ErrSSRFBlockedIP},
		{"alicloud_metadata_100_100", "tcp4", "100.100.100.200:443", ErrSSRFBlockedIP},
		{"cloud_metadata_169_254", "tcp4", "169.254.169.254:443", ErrSSRFBlockedIP},
		{"benchmark_198_18", "tcp4", "198.18.0.1:443", ErrSSRFBlockedIP},
		{"multicast_v4", "tcp4", "224.0.0.1:443", ErrSSRFBlockedIP},
		{"reserved_240", "tcp4", "240.0.0.1:443", ErrSSRFBlockedIP},
		{"ipv6_loopback", "tcp6", "[::1]:443", ErrSSRFBlockedIP},
		{"ipv6_unspecified", "tcp6", "[::]:443", ErrSSRFBlockedIP},
		{"ipv4_mapped_loopback", "tcp6", "[::ffff:127.0.0.1]:443", ErrSSRFBlockedIP},
		{"ipv4_mapped_metadata", "tcp6", "[::ffff:169.254.169.254]:443", ErrSSRFBlockedIP},
		{"ipv4_mapped_alicloud_meta", "tcp6", "[::ffff:100.100.100.200]:443", ErrSSRFBlockedIP},
		{"ipv4_mapped_rfc1918", "tcp6", "[::ffff:10.0.0.1]:443", ErrSSRFBlockedIP},
		{"nat64_wellknown", "tcp6", "[64:ff9b::a9fe:a9fe]:443", ErrSSRFBlockedIP},
		{"nat64_local", "tcp6", "[64:ff9b:1::1]:443", ErrSSRFBlockedIP},
		{"6to4_tunnel", "tcp6", "[2002:7f00:1::1]:443", ErrSSRFBlockedIP},
		{"teredo_tunnel", "tcp6", "[2001::1]:443", ErrSSRFBlockedIP},
		{"ipv6_ula_private", "tcp6", "[fd12:3456:789a::1]:443", ErrSSRFBlockedIP},
		{"ipv6_link_local", "tcp6", "[fe80::1]:443", ErrSSRFBlockedIP},
		{"ipv6_multicast", "tcp6", "[ff02::1]:443", ErrSSRFBlockedIP},
	}

	for _, tc := range blockedCases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateTargetAddrPort(tc.network, tc.addr, []uint16{443, 8443}, nil)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("case %s: got err=%v, want %v", tc.name, err, tc.wantErr)
			}
		})
	}

	// Legitimate public IPv4 and IPv6 addresses on port 443 must pass.
	if err := ValidateTargetAddrPort("tcp4", "1.1.1.1:443", []uint16{443}, nil); err != nil {
		t.Fatalf("expected public IPv4 1.1.1.1:443 allowed, got %v", err)
	}
	if err := ValidateTargetAddrPort("tcp6", "[2606:4700:4700::1111]:443", []uint16{443}, nil); err != nil {
		t.Fatalf("expected public IPv6 allowed, got %v", err)
	}
}

func TestSafeHTTPClientBlocksLoopbackProxyAndRedirects(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("pong"))
	})
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	_, portStr, err := net.SplitHostPort(u.Host)
	if err != nil {
		t.Fatal(err)
	}
	portNum, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		t.Fatal(err)
	}

	// Inject hostile HTTP_PROXY environment variable to verify Proxy: nil ignores it.
	t.Setenv("HTTP_PROXY", srv.URL)
	t.Setenv("HTTPS_PROXY", srv.URL)

	// 1. Default SaaS-grade client (no AdminAllowCIDRs) must block loopback connect.
	strictClient := NewSafeHTTPClient(ClientOptions{
		Timeout:      2 * time.Second,
		AllowedPorts: []uint16{uint16(portNum)},
	})
	resp, err := strictClient.Get(srv.URL + "/ok")
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, ErrSSRFBlockedIP) {
		t.Fatalf("expected ErrSSRFBlockedIP on loopback server, got %v", err)
	}

	// 2. Local admin allowlisted CIDR permits 200 OK, but CheckRedirect still hard-blocks 302!
	localAdminClient := NewSafeHTTPClient(ClientOptions{
		Timeout:         2 * time.Second,
		AllowedPorts:    []uint16{uint16(portNum)},
		AdminAllowCIDRs: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
	})
	okResp, err := localAdminClient.Get(srv.URL + "/ok")
	if err != nil {
		t.Fatalf("expected allowlisted local call to succeed, got %v", err)
	}
	_ = okResp.Body.Close()
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", okResp.StatusCode)
	}

	redirResp, err := localAdminClient.Get(srv.URL + "/redirect")
	if redirResp != nil {
		_ = redirResp.Body.Close()
	}
	if !errors.Is(err, ErrRedirectForbidden) {
		t.Fatalf("expected ErrRedirectForbidden on 302 redirect, got %v", err)
	}
}
