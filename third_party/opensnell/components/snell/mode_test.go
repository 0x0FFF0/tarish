/*
 * This file is part of opensnell.
 * SPDX-License-Identifier: GPL-3.0-or-later
 */

package snell

import (
	"context"
	"io"
	"net"
	"testing"
	"time"
)

// startModeServer brings up an in-process snell server in the given encryption
// mode and returns its addr.
func startModeServer(t *testing.T, psk, mode string) string {
	t.Helper()
	cfg := ServerConfig{PSK: psk, V6: true, Mode: mode, UDP: true, QUIC: false, IPv6: true}
	srv, err := NewServer(cfg, discardLogger())
	if err != nil {
		t.Fatalf("NewServer(mode=%s): %v", mode, err)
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

// TestModeTCP exercises a multi-frame TCP echo through each encryption mode,
// client and server agreeing on the mode (the b3 cross-mode contract).
func TestModeTCP(t *testing.T) {
	for _, mode := range []string{ModeDefault, ModeUnshaped, ModeUnsafeRaw} {
		mode := mode
		t.Run(mode, func(t *testing.T) {
			psk := "mode-tcp-test-psk-0123456789"
			echoPort := startTCPEcho(t)
			serverAddr := startModeServer(t, psk, mode)

			cli, err := NewClient(ClientConfig{Server: serverAddr, PSK: psk, Version: "v6", Mode: mode}, discardLogger())
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			conn, err := cli.DialTCP(ctx, "127.0.0.1", uint16(echoPort))
			if err != nil {
				t.Fatalf("DialTCP: %v", err)
			}
			defer conn.Close()

			// >1 MaxPayloadLength to force multiple frames.
			want := make([]byte, 40000)
			for i := range want {
				want[i] = byte(i*7 + 3)
			}
			go func() { _, _ = conn.Write(want) }()

			got := make([]byte, len(want))
			if _, err := io.ReadFull(conn, got); err != nil {
				t.Fatalf("read echo: %v", err)
			}
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("echo mismatch at %d: got %d want %d", i, got[i], want[i])
				}
			}
		})
	}
}

// TestModeUDP exercises UDP-over-TCP datagram framing through each mode.
func TestModeUDP(t *testing.T) {
	for _, mode := range []string{ModeDefault, ModeUnshaped, ModeUnsafeRaw} {
		mode := mode
		t.Run(mode, func(t *testing.T) {
			psk := "mode-udp-test-psk-0123456789"
			echoAddr := startUDPEcho(t)
			serverAddr := startModeServer(t, psk, mode)

			cli, err := NewClient(ClientConfig{Server: serverAddr, PSK: psk, Version: "v6", Mode: mode}, discardLogger())
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			pc, err := cli.DialUDP(ctx)
			if err != nil {
				t.Fatalf("DialUDP: %v", err)
			}
			defer pc.Close()

			target := &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: echoAddr.Port}
			for _, msg := range []string{"ping-1", "second-datagram", "third"} {
				if _, err := pc.WriteTo([]byte(msg), target); err != nil {
					t.Fatalf("WriteTo: %v", err)
				}
				_ = pc.SetReadDeadline(time.Now().Add(3 * time.Second))
				buf := make([]byte, 2048)
				n, _, err := pc.ReadFrom(buf)
				if err != nil {
					t.Fatalf("ReadFrom: %v", err)
				}
				if string(buf[:n]) != msg {
					t.Fatalf("udp echo mismatch: got %q want %q", string(buf[:n]), msg)
				}
			}
		})
	}
}

// TestModeMismatchFails confirms a client and server on different modes cannot
// talk to each other (the b3 "modes must match" contract).
func TestModeMismatchFails(t *testing.T) {
	psk := "mode-mismatch-psk-0123456789"
	echoPort := startTCPEcho(t)
	serverAddr := startModeServer(t, psk, ModeUnshaped)

	cli, err := NewClient(ClientConfig{Server: serverAddr, PSK: psk, Version: "v6", Mode: ModeDefault}, discardLogger())
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	conn, err := cli.DialTCP(ctx, "127.0.0.1", uint16(echoPort))
	if err != nil {
		return // already failed at dial — also acceptable
	}
	defer conn.Close()

	// The server (unshaped) cannot authenticate the client's shaped frames, so
	// the request never reaches the echo upstream: the round-trip must error.
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	_, _ = conn.Write([]byte("hello-mismatch"))
	buf := make([]byte, 64)
	if n, rerr := conn.Read(buf); rerr == nil && n > 0 {
		t.Fatalf("expected mode-mismatch round-trip to fail, but read %d bytes back", n)
	}
}

func TestNormalizeMode(t *testing.T) {
	cases := map[string]string{
		"":           ModeDefault,
		"default":    ModeDefault,
		"unshaped":   ModeUnshaped,
		"UNSHAPED":   ModeUnshaped,
		"unsafe-raw": ModeUnsafeRaw,
		"unsafe_raw": ModeUnsafeRaw,
		"raw":        ModeUnsafeRaw,
	}
	for in, want := range cases {
		got, err := NormalizeMode(in)
		if err != nil {
			t.Fatalf("NormalizeMode(%q): %v", in, err)
		}
		if got != want {
			t.Fatalf("NormalizeMode(%q) = %q; want %q", in, got, want)
		}
	}
	if _, err := NormalizeMode("bogus"); err == nil {
		t.Fatal("expected error for bogus mode")
	}
}
