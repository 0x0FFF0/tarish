/*
 * This file is part of opensnell.
 * SPDX-License-Identifier: GPL-3.0-or-later
 */

package snell

import (
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

func TestNormalizeListenAddr(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		// Bracketless IPv6 (official snell-server form) gets bracketed.
		{"::0:59283", "[::0]:59283"},
		{":::2333", "[::]:2333"},
		{"2001:db8::1:8080", "[2001:db8::1]:8080"},
		// Already-valid forms are untouched.
		{"0.0.0.0:2333", "0.0.0.0:2333"},
		{"[::]:2333", "[::]:2333"},
		{"[::0]:59283", "[::0]:59283"},
		{":2333", ":2333"},
		{"127.0.0.1:1080", "127.0.0.1:1080"},
		// Things we can't confidently interpret pass through unchanged.
		{"", ""},
		{"2333", "2333"},
		{"::1", "::1"},
	}
	for _, c := range cases {
		if got := normalizeListenAddr(c.in); got != c.want {
			t.Errorf("normalizeListenAddr(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestSplitListenAddrs(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"0.0.0.0:7177", []string{"0.0.0.0:7177"}},
		{"0.0.0.0:7177,[::]:7177", []string{"0.0.0.0:7177", "[::]:7177"}},
		{" 0.0.0.0:7177 , ::0:7177 ,", []string{"0.0.0.0:7177", "[::0]:7177"}},
		{"", nil},
	}
	for _, c := range cases {
		got := splitListenAddrs(c.in)
		if len(got) != len(c.want) {
			t.Errorf("splitListenAddrs(%q) = %q, want %q", c.in, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("splitListenAddrs(%q) = %q, want %q", c.in, got, c.want)
				break
			}
		}
	}
}

func TestListenNetwork(t *testing.T) {
	cases := []struct {
		base, addr string
		multi      bool
		want       string
	}{
		// A single address keeps Go's default, so 0.0.0.0 stays dual-stack and
		// existing deployments keep their IPv6 clients.
		{"tcp", "0.0.0.0:2333", false, "tcp"},
		{"tcp", "[::]:2333", false, "tcp"},
		// Several addresses pin each literal to its family so they don't collide.
		{"tcp", "0.0.0.0:2333", true, "tcp4"},
		{"tcp", "[::]:2333", true, "tcp6"},
		{"tcp", "[2001:db8::1]:2333", true, "tcp6"},
		{"tcp", ":2333", true, "tcp"},            // bare port: let Go decide
		{"tcp", "example.com:2333", true, "tcp"}, // hostname: let Go decide
		{"udp", "0.0.0.0:2333", true, "udp4"},
	}
	for _, c := range cases {
		if got := listenNetwork(c.base, c.addr, c.multi); got != c.want {
			t.Errorf("listenNetwork(%q, %q, %v) = %q; want %q", c.base, c.addr, c.multi, got, c.want)
		}
	}
}

func TestV6PSKLength(t *testing.T) {
	cases := []struct {
		psk string
		ok  bool
	}{
		{strings.Repeat("a", 11), false},
		{strings.Repeat("a", 12), true},
		{strings.Repeat("a", 255), true},
		{strings.Repeat("a", 256), false},
	}
	for _, c := range cases {
		_, err := NewServer(ServerConfig{PSK: c.psk, V6: true}, discardLogger())
		if (err == nil) != c.ok {
			t.Errorf("v6 psk len %d: err = %v, want ok=%v", len(c.psk), err, c.ok)
		}
	}
	// v5 keeps accepting short PSKs.
	if _, err := NewServer(ServerConfig{PSK: "short"}, discardLogger()); err != nil {
		t.Errorf("v5 short psk rejected: %v", err)
	}
}

func TestListenAndServeMulti(t *testing.T) {
	srv, err := NewServer(ServerConfig{Listen: "127.0.0.1:0,127.0.0.1:0", PSK: "multi-listen-psk-0123", V6: true}, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	if len(srv.listenAddrs) != 2 {
		t.Fatalf("listenAddrs = %q, want 2 entries", srv.listenAddrs)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.ListenAndServe(ctx) }()
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ListenAndServe: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ListenAndServe did not return after cancel")
	}

	// The official dual-stack form: same port on 0.0.0.0 and [::].
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	dual, err := NewServer(ServerConfig{Listen: fmt.Sprintf("0.0.0.0:%d,[::]:%d", port, port), PSK: "multi-listen-psk-0123", V6: true}, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	dctx, dcancel := context.WithCancel(context.Background())
	ddone := make(chan error, 1)
	go func() { ddone <- dual.ListenAndServe(dctx) }()
	time.Sleep(100 * time.Millisecond)
	dcancel()
	if err := <-ddone; err != nil {
		t.Fatalf("dual-stack same-port listen: %v", err)
	}

	// A bad address fails startup.
	bad, _ := NewServer(ServerConfig{Listen: "127.0.0.1:0,bogus", PSK: "multi-listen-psk-0123", V6: true}, discardLogger())
	if err := bad.ListenAndServe(context.Background()); err == nil {
		t.Fatal("expected error for bad listen address")
	}
}
