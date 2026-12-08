/*
 * This file is part of opensnell.
 * SPDX-License-Identifier: GPL-3.0-or-later
 *
 * Tests for the outbound IP-family policy (dns-ip-preference) and the
 * snell-server v6.0.0rc2 "IPvN target is disabled by server configuration"
 * rejection of IP-literal targets whose family is disabled.
 */

package snell

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestOrderByPreference(t *testing.T) {
	mk := func(ss ...string) []netip.Addr {
		out := make([]netip.Addr, 0, len(ss))
		for _, s := range ss {
			out = append(out, netip.MustParseAddr(s))
		}
		return out
	}
	join := func(as []netip.Addr) string {
		ps := make([]string, len(as))
		for i, a := range as {
			ps[i] = a.String()
		}
		return strings.Join(ps, ",")
	}
	in := mk("203.0.113.1", "2001:db8::1", "203.0.113.2", "2001:db8::2")
	cases := map[string]string{
		"prefer-ipv4": "203.0.113.1,203.0.113.2,2001:db8::1,2001:db8::2",
		"prefer-ipv6": "2001:db8::1,2001:db8::2,203.0.113.1,203.0.113.2",
		"default":     "203.0.113.1,2001:db8::1,203.0.113.2,2001:db8::2", // unchanged
		"ipv4-only":   "203.0.113.1,2001:db8::1,203.0.113.2,2001:db8::2", // unchanged
	}
	for pref, want := range cases {
		s := &Server{cfg: ServerConfig{IPPreference: pref, IPv6: true}}
		got := join(s.orderByPreference(in))
		if got != want {
			t.Errorf("pref=%s: order = %s; want %s", pref, got, want)
		}
	}
}

func TestNormalizeIPPreference(t *testing.T) {
	cases := map[string]string{
		"":            "",
		"  default  ": "default",
		"PREFER-IPV4": "prefer-ipv4",
		"prefer-ipv6": "prefer-ipv6",
		"ipv4-only":   "ipv4-only",
		"IPv6-Only":   "ipv6-only",
		"bogus":       "",
		"prefer_ipv4": "", // underscore is not an accepted spelling
		// Official aliases canonicalize to the primary spelling.
		"first-result":   "default",
		"ipv4-preferred": "prefer-ipv4",
		"IPv6-Preferred": "prefer-ipv6",
		"only-ipv4":      "ipv4-only",
		"only-ipv6":      "ipv6-only",
	}
	for in, want := range cases {
		if got := normalizeIPPreference(in); got != want {
			t.Fatalf("normalizeIPPreference(%q) = %q; want %q", in, got, want)
		}
	}
}

func TestOutboundNetworkAndFamilyPolicy(t *testing.T) {
	type want struct {
		net4, net6       string
		allowV4, allowV6 bool
	}
	cases := []struct {
		name string
		cfg  ServerConfig
		want want
	}{
		{"default-pref", ServerConfig{IPPreference: "default", IPv6: true}, want{"tcp", "udp", true, true}},
		{"prefer-ipv4", ServerConfig{IPPreference: "prefer-ipv4", IPv6: true}, want{"tcp", "udp", true, true}},
		{"prefer-ipv6", ServerConfig{IPPreference: "prefer-ipv6", IPv6: true}, want{"tcp", "udp", true, true}},
		{"ipv4-only", ServerConfig{IPPreference: "ipv4-only"}, want{"tcp4", "udp4", true, false}},
		{"ipv6-only", ServerConfig{IPPreference: "ipv6-only"}, want{"tcp6", "udp6", false, true}},
		{"legacy-ipv6-true", ServerConfig{IPv6: true}, want{"tcp", "udp", true, true}},
		{"legacy-ipv6-false", ServerConfig{IPv6: false}, want{"tcp4", "udp4", true, false}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := &Server{cfg: c.cfg}
			if got := s.outboundNetwork("tcp"); got != c.want.net4 {
				t.Errorf("outboundNetwork(tcp) = %q; want %q", got, c.want.net4)
			}
			if got := s.outboundNetwork("udp"); got != c.want.net6 {
				t.Errorf("outboundNetwork(udp) = %q; want %q", got, c.want.net6)
			}
			if got := s.allowV4(); got != c.want.allowV4 {
				t.Errorf("allowV4() = %v; want %v", got, c.want.allowV4)
			}
			if got := s.allowV6(); got != c.want.allowV6 {
				t.Errorf("allowV6() = %v; want %v", got, c.want.allowV6)
			}
		})
	}
}

func TestDisabledLiteralError(t *testing.T) {
	cases := []struct {
		pref, host string
		wantFamily string // "" means not disabled
	}{
		{"ipv4-only", "2001:db8::1", "IPv6"},
		{"ipv4-only", "1.2.3.4", ""},
		{"ipv4-only", "example.com", ""}, // hostname passes through
		{"ipv6-only", "1.2.3.4", "IPv4"},
		{"ipv6-only", "2001:db8::1", ""},
		{"ipv6-only", "example.com", ""},
		{"default", "1.2.3.4", ""},
		{"default", "2001:db8::1", ""},
	}
	for _, c := range cases {
		s := &Server{cfg: ServerConfig{IPPreference: c.pref, IPv6: true}}
		msg, family, disabled := s.disabledLiteralError(c.host)
		if c.wantFamily == "" {
			if disabled {
				t.Errorf("pref=%s host=%s: unexpectedly disabled (%q)", c.pref, c.host, msg)
			}
			continue
		}
		if !disabled || family != c.wantFamily {
			t.Errorf("pref=%s host=%s: got (family=%q disabled=%v); want family=%q", c.pref, c.host, family, disabled, c.wantFamily)
		}
		if !strings.Contains(msg, c.wantFamily+" target is disabled by server configuration") {
			t.Errorf("pref=%s host=%s: message %q missing expected text", c.pref, c.host, msg)
		}
	}
}

// startPolicyServer brings up an in-process v6 server with the given IP-family
// preference and returns its addr.
func startPolicyServer(t *testing.T, psk, pref string) string {
	t.Helper()
	cfg := ServerConfig{PSK: psk, V6: true, UDP: true, QUIC: false, IPPreference: pref, IPv6: true}
	srv, err := NewServer(cfg, discardLogger())
	if err != nil {
		t.Fatalf("NewServer(pref=%s): %v", pref, err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("server listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); _ = ln.Close() })
	go func() { _ = srv.ServeListener(ctx, ln) }()
	return ln.Addr().String()
}

// TestDisabledLiteralTCPRejection is the end-to-end rc2 check: a client that
// CONNECTs to an IP literal of a disabled family gets the clear server error.
func TestDisabledLiteralTCPRejection(t *testing.T) {
	cases := []struct {
		pref, host, wantMsg string
	}{
		{"ipv4-only", "2001:db8::1", "IPv6 target is disabled by server configuration"},
		{"ipv6-only", "203.0.113.7", "IPv4 target is disabled by server configuration"},
	}
	for _, c := range cases {
		t.Run(c.pref, func(t *testing.T) {
			psk := "ip-policy-test-psk-0123456789"
			serverAddr := startPolicyServer(t, psk, c.pref)

			cli, err := NewClient(ClientConfig{Server: serverAddr, PSK: psk, Version: "v6"}, discardLogger())
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			conn, err := cli.DialTCP(ctx, c.host, 80)
			if err != nil {
				// A dial-time error is acceptable too, as long as it carries the message.
				if !strings.Contains(err.Error(), c.wantMsg) {
					t.Fatalf("DialTCP error %q missing %q", err.Error(), c.wantMsg)
				}
				return
			}
			defer conn.Close()

			_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
			buf := make([]byte, 256)
			_, rerr := conn.Read(buf)
			if rerr == nil {
				t.Fatalf("expected rejection error, got nil")
			}
			if !strings.Contains(rerr.Error(), c.wantMsg) {
				t.Fatalf("rejection error %q missing %q", rerr.Error(), c.wantMsg)
			}
		})
	}
}
