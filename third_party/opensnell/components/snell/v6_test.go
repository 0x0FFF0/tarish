/*
 * This file is part of opensnell.
 * SPDX-License-Identifier: GPL-3.0-or-later
 */

package snell

import (
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// startTCPEcho starts a local TCP echo server and returns its port.
func startTCPEcho(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("tcp echo listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) { defer c.Close(); _, _ = io.Copy(c, c) }(c)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

// startUDPEcho starts a local UDP echo server and returns its addr.
func startUDPEcho(t *testing.T) *net.UDPAddr {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("udp echo listen: %v", err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	go func() {
		buf := make([]byte, 2048)
		for {
			n, addr, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = pc.WriteTo(buf[:n], addr)
		}
	}()
	return pc.LocalAddr().(*net.UDPAddr)
}

// startV6Server brings up an in-process snell v6 server and returns its addr.
func startV6Server(t *testing.T, psk string) string {
	t.Helper()
	cfg := ServerConfig{PSK: psk, V6: true, UDP: true, QUIC: false, IPv6: true}
	srv, err := NewServer(cfg, discardLogger())
	if err != nil {
		t.Fatalf("NewServer: %v", err)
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

func TestV6TCP(t *testing.T) {
	psk := "v6-tcp-test-psk-0123456789"
	echoPort := startTCPEcho(t)
	serverAddr := startV6Server(t, psk)

	cli, err := NewClient(ClientConfig{Server: serverAddr, PSK: psk, Version: "v6"}, discardLogger())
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

	// Send a multi-frame payload to exercise the multi-frame header-AAD path.
	want := make([]byte, 0, 5000)
	for i := 0; i < 5000; i++ {
		want = append(want, byte(i))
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
}

func TestV6UDP(t *testing.T) {
	psk := "v6-udp-test-psk-0123456789"
	echoAddr := startUDPEcho(t)
	serverAddr := startV6Server(t, psk)

	cli, err := NewClient(ClientConfig{Server: serverAddr, PSK: psk, Version: "v6"}, discardLogger())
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
}
