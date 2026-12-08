/*
 * This file is part of opensnell.
 * SPDX-License-Identifier: GPL-3.0-or-later
 */

package snell

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// TestFrameSizes checks the v6 streaming split over many random draws: sizes sum
// to n, every frame is within [lo, hi] (no tiny trailer once n >= lo), and a
// 32 KiB relay buffer no longer splits into a fixed repeating pattern.
func TestFrameSizes(t *testing.T) {
	rng := mrand.New(mrand.NewPCG(1, 2))
	for _, hi := range []int{12288, 13777, MaxPayloadLength, 1, 2, 7} {
		lo := hi / 2
		for _, n := range []int{0, 1, lo - 1, lo, hi, hi + 1, hi + lo - 1, 2*hi + 3, 32768, 32769, 1 << 20} {
			if n < 0 || (hi < 1000 && n > 1<<14) {
				continue // tiny caps on huge inputs only cost time, not coverage
			}
			for trial := 0; trial < 200; trial++ {
				got := frameSizes(n, lo, hi, rng.IntN)
				sum := 0
				for _, s := range got {
					if s > hi {
						t.Fatalf("hi=%d n=%d: frame %d > hi (%v)", hi, n, s, got)
					}
					if s < 1 {
						t.Fatalf("hi=%d n=%d: empty frame (%v)", hi, n, got)
					}
					if n >= lo && lo >= 1 && s < lo {
						t.Fatalf("hi=%d n=%d: frame %d < lo=%d (%v)", hi, n, s, lo, got)
					}
					sum += s
				}
				if sum != n {
					t.Fatalf("hi=%d n=%d: sizes %v sum to %d", hi, n, got, sum)
				}
			}
		}
	}

	// The old greedy split turned every 32 KiB buffer into "16383, 16383, 2".
	// The new split must never emit that tiny trailer, and must not lock into
	// one fixed pattern across buffers.
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		got := frameSizes(32768, MaxPayloadLength/2, MaxPayloadLength, rng.IntN)
		for _, s := range got {
			if s < 1000 {
				t.Fatalf("32 KiB split produced a %d-byte frame: %v", s, got)
			}
		}
		seen[fmt.Sprint(got)] = true
	}
	if len(seen) < 10 {
		t.Fatalf("32 KiB split is too regular: only %d distinct patterns in 50 draws", len(seen))
	}
}

// TestV6FrameCapBand checks the per-PSK frame cap stays in the band the
// official server was observed to use, and is stable for a PSK.
func TestV6FrameCapBand(t *testing.T) {
	for _, psk := range []string{"aaaaaaaaaaaaaaaa", "0123456789abcdef", "correct-horse-battery-staple"} {
		a := DeriveV6b2Profile([]byte(psk)).frameCap
		b := DeriveV6b2Profile([]byte(psk)).frameCap
		if a != b {
			t.Fatalf("frameCap not deterministic for %q: %d vs %d", psk, a, b)
		}
		if a < 12288 || a > MaxPayloadLength {
			t.Fatalf("frameCap %d for %q outside [12288, %d]", a, psk, MaxPayloadLength)
		}
	}
}

// TestUpstreamClosedBeforeData checks that an upstream which accepts and then
// closes without sending a byte is reported to the client as an error, not as
// an established-then-empty tunnel. Codes measured live against the official
// v6.0.0 server: a clean close (FIN) is 255 "end of file" (101 "Remote EOF"
// on a reuse session), an RST is 4 "connection reset by peer".
func TestUpstreamClosedBeforeData(t *testing.T) {
	for _, tc := range []struct {
		name  string
		rst   bool
		reuse bool
		code  byte
		msg   string
	}{
		{"fin", false, false, errCodeEOF, "end of file"},
		{"rst", true, false, errCodeReset, "connection reset by peer"},
		{"fin-reuse", false, true, errCodeRemoteEOF, "Remote EOF"},
		{"rst-reuse", true, true, errCodeReset, "connection reset by peer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			up, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("listen upstream: %v", err)
			}
			defer up.Close()
			go func() {
				for {
					c, err := up.Accept()
					if err != nil {
						return
					}
					// Wait for the forwarded request so the close lands after
					// the relay starts, as with a real upstream.
					_, _ = c.Read(make([]byte, 16))
					if tc.rst {
						_ = c.(*net.TCPConn).SetLinger(0)
					}
					c.Close()
				}
			}()
			upPort := up.Addr().(*net.TCPAddr).Port

			psk := "closed-before-data-psk-01234567"
			addr := startModeServer(t, psk, ModeDefault)
			cli, err := NewClient(ClientConfig{Server: addr, PSK: psk, Version: "v6", Reuse: tc.reuse}, discardLogger())
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			conn, err := cli.DialTCP(ctx, "127.0.0.1", uint16(upPort))
			if err != nil {
				t.Fatalf("DialTCP: %v", err)
			}
			defer conn.Close()
			_, _ = conn.Write([]byte("x"))
			_, err = conn.Read(make([]byte, 16))
			var ae *AppError
			if !errors.As(err, &ae) || ae.Code != tc.code || !strings.Contains(ae.Message, tc.msg) {
				t.Fatalf("expected AppError code %d %q, got %v", tc.code, tc.msg, err)
			}
		})
	}
}

// TestV6PaddedZeroChunkRoundTrip verifies the v6 default wire now emits AND
// accepts a *padded* zero chunk (the official half-close frame shape). It writes
// a real payload, then a zero chunk, then another payload on one v6 pipe and
// reads them back, asserting the zero chunk surfaces as ErrZeroChunk and the
// stream stays frame-aligned for the payload that follows.
func TestV6PaddedZeroChunkRoundTrip(t *testing.T) {
	psk := []byte("padded-zero-chunk-psk-0123456789")
	prof := DeriveV6b2Profile(psk)
	perm, mask := prof.Perm(), prof.Mask()

	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	w := newV6Conn(c1, psk, prof, perm, mask)
	r := newV6Conn(c2, psk, prof, perm, mask)

	first := bytes.Repeat([]byte("A"), 500)
	second := bytes.Repeat([]byte("B"), 300)
	writeErr := make(chan error, 1)
	go func() {
		if _, err := w.Write(first); err != nil {
			writeErr <- err
			return
		}
		if _, err := w.Write(nil); err != nil { // padded zero chunk (half-close)
			writeErr <- err
			return
		}
		if _, err := w.Write(second); err != nil {
			writeErr <- err
			return
		}
		writeErr <- nil
	}()

	buf := make([]byte, 4096)
	got := make([]byte, 0, len(first))
	for len(got) < len(first) {
		n, err := r.Read(buf)
		got = append(got, buf[:n]...)
		if err != nil {
			t.Fatalf("read first payload: %v", err)
		}
	}
	if !bytes.Equal(got, first) {
		t.Fatalf("first payload mismatch")
	}
	// Next read must be the zero chunk (half-close), not an error, and must have
	// consumed its padding so the following payload stays aligned.
	if _, err := r.Read(buf); !errors.Is(err, ErrZeroChunk) {
		t.Fatalf("expected ErrZeroChunk, got %v", err)
	}
	got2 := make([]byte, 0, len(second))
	for len(got2) < len(second) {
		n, err := r.Read(buf)
		got2 = append(got2, buf[:n]...)
		if err != nil {
			t.Fatalf("read second payload after zero chunk: %v", err)
		}
	}
	if !bytes.Equal(got2, second) {
		t.Fatalf("payload after padded zero chunk mismatch (stream misaligned)")
	}
	if err := <-writeErr; err != nil {
		t.Fatalf("writer: %v", err)
	}

	// The emitted zero chunk must actually carry padding (fingerprint parity),
	// i.e. padLenFor for a zero chunk at frame index 1 is > 0 for this PSK.
	if pl := prof.padLenFor(prof.shape, 1, 0, prof.HeaderAADLen(1), false); pl == 0 {
		t.Fatalf("zero-chunk padLen is 0; expected padded half-close frame")
	}
}

// TestV6ReuseTwoSessions drives two CONNECT sessions over one reuse-mode TCP
// connection through the full client+server stack. Before the padded-zero-chunk
// fix the server dropped the connection after session 1, so session 2 failed.
func TestV6ReuseTwoSessions(t *testing.T) {
	psk := "reuse-two-session-psk-0123456789"
	echoPort := startTCPEcho(t)
	cfg := ServerConfig{PSK: psk, V6: true, Mode: ModeDefault, UDP: false, QUIC: false, IPv6: true}
	srv, err := NewServer(cfg, discardLogger())
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); _ = ln.Close() })
	go func() { _ = srv.ServeListener(ctx, ln) }()

	cli, err := NewClient(ClientConfig{Server: ln.Addr().String(), PSK: psk, Version: "v6", Reuse: true}, discardLogger())
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	for session := 0; session < 2; session++ {
		dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
		conn, err := cli.DialTCP(dctx, "127.0.0.1", uint16(echoPort))
		if err != nil {
			dcancel()
			t.Fatalf("session %d DialTCP: %v", session, err)
		}
		msg := []byte("reuse-session-probe")
		if _, err := conn.Write(msg); err != nil {
			conn.Close()
			dcancel()
			t.Fatalf("session %d write: %v", session, err)
		}
		if cw, ok := conn.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
		got := make([]byte, len(msg))
		if _, err := io.ReadFull(conn, got); err != nil {
			conn.Close()
			dcancel()
			t.Fatalf("session %d read echo: %v", session, err)
		}
		if !bytes.Equal(got, msg) {
			conn.Close()
			dcancel()
			t.Fatalf("session %d echo mismatch: %q", session, got)
		}
		conn.Close()
		dcancel()
	}
}

// TestHandshakeTimeout verifies the server drops a connection that connects but
// never completes a valid request, instead of holding the goroutine forever.
func TestHandshakeTimeout(t *testing.T) {
	cfg := ServerConfig{PSK: "handshake-timeout-psk-0123456789", V6: true, Mode: ModeDefault, QUIC: false, IPv6: true, HandshakeTimeout: 200 * time.Millisecond}
	srv, err := NewServer(cfg, discardLogger())
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); _ = ln.Close() })
	go func() { _ = srv.ServeListener(ctx, ln) }()

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	// Send nothing. The server must close the connection within a few multiples
	// of the (shrunk) handshake timeout.
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, err := conn.Read(make([]byte, 1))
	if n != 0 || err == nil {
		t.Fatalf("expected server to close idle pre-handshake connection, read n=%d err=%v", n, err)
	}
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatalf("server did not close the idle connection within the window (our read timed out first)")
	}
}

// TestClassifyUpstreamError maps common dial errors to the official codes.
func TestClassifyUpstreamError(t *testing.T) {
	// A realistic refused error: net.OpError -> os.SyscallError -> ECONNREFUSED.
	refused := &net.OpError{Op: "dial", Err: &os.SyscallError{Syscall: "connect", Err: syscall.ECONNREFUSED}}
	if code, msg := classifyUpstreamError(refused); code != errCodeRefused || msg != "connection refused" {
		t.Errorf("refused -> (%d,%q); want (%d,\"connection refused\")", code, msg, errCodeRefused)
	}
	dns := &net.DNSError{Err: "no such host", Name: "nonexistent.invalid"}
	if code, msg := classifyUpstreamError(dns); code != errCodeDNSFailed || msg != "DNS Failed" {
		t.Errorf("dns -> (%d,%q); want (%d,\"DNS Failed\")", code, msg, errCodeDNSFailed)
	}
	if code, _ := classifyUpstreamError(syscall.ECONNRESET); code != errCodeReset {
		t.Errorf("reset -> code %d; want %d", code, errCodeReset)
	}
	timedOut := &net.OpError{Op: "dial", Err: &os.SyscallError{Syscall: "connect", Err: syscall.ETIMEDOUT}}
	if code, msg := classifyUpstreamError(timedOut); code != errCodeTimeout || msg != "connection timed out" {
		t.Errorf("ETIMEDOUT -> (%d,%q); want (%d,\"connection timed out\")", code, msg, errCodeTimeout)
	}
	deadline := &net.OpError{Op: "dial", Err: os.ErrDeadlineExceeded}
	if code, _ := classifyUpstreamError(deadline); code != errCodeTimeout {
		t.Errorf("dial deadline -> code %d; want %d", code, errCodeTimeout)
	}
	if code, _ := classifyUpstreamError(errors.New("weird")); code != errCodeGeneric {
		t.Errorf("generic -> code %d; want %d", code, errCodeGeneric)
	}
}

// TestReuseIdleTimeout checks that a reuse-mode connection left idle after a
// completed session is dropped by the server once ReuseIdleTimeout elapses.
func TestReuseIdleTimeout(t *testing.T) {
	psk := "reuse-idle-timeout-psk-0123456789"
	echoPort := startTCPEcho(t)
	cfg := ServerConfig{PSK: psk, V6: true, Mode: ModeDefault, IPv6: true, ReuseIdleTimeout: 300 * time.Millisecond}
	srv, err := NewServer(cfg, discardLogger())
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); _ = ln.Close() })
	go func() { _ = srv.ServeListener(ctx, ln) }()

	raw, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer raw.Close()
	prof := DeriveV6b2Profile([]byte(psk))
	s := StreamConnV6(raw, []byte(psk), prof, prof.Perm(), prof.Mask())

	// One complete reuse session: request, our half-close, echo, server half-close.
	if err := WriteHeader(s, "127.0.0.1", uint16(echoPort), true); err != nil {
		t.Fatalf("WriteHeader: %v", err)
	}
	if _, err := s.Write([]byte("hi")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := writeZeroChunk(s); err != nil {
		t.Fatalf("zero chunk: %v", err)
	}
	_ = raw.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 64)
	got := []byte{}
	for {
		n, err := s.Read(buf)
		got = append(got, buf[:n]...)
		if errors.Is(err, ErrZeroChunk) {
			break
		}
		if err != nil {
			t.Fatalf("session read: %v (got %q)", err, got)
		}
	}
	if string(got) != "hi" {
		t.Fatalf("echo = %q; want \"hi\"", got)
	}

	// Now stay idle. The server must close the connection after ~300 ms.
	start := time.Now()
	_ = raw.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, err := raw.Read(buf)
	if n != 0 || err == nil {
		t.Fatalf("expected the server to drop the idle reuse conn, read n=%d err=%v", n, err)
	}
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatalf("server kept the idle reuse conn open past %v", time.Since(start))
	}
}

type countingListener struct {
	net.Listener
	n atomic.Int32
}

func (l *countingListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.n.Add(1)
	}
	return c, err
}

// TestV6ReuseAfterReadToEOF is the relay's access pattern: write, half-close,
// read the response until EOF (which consumes the server's zero chunk), then
// Close. Close used to wait for a second zero chunk, time out after 500 ms and
// drop the connection, so a SOCKS client never reused anything. Every session
// must now ride the same TCP connection, with no v5-style two-use cap on v6.
func TestV6ReuseAfterReadToEOF(t *testing.T) {
	psk := "reuse-read-to-eof-psk-0123456789"
	echoPort := startTCPEcho(t)
	srv, err := NewServer(ServerConfig{PSK: psk, V6: true, Mode: ModeDefault, IPv6: true}, discardLogger())
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ln := &countingListener{Listener: raw}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); _ = ln.Close() })
	go func() { _ = srv.ServeListener(ctx, ln) }()

	cli, err := NewClient(ClientConfig{Server: ln.Addr().String(), PSK: psk, Version: "v6", Reuse: true}, discardLogger())
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	const sessions = 4
	for i := 0; i < sessions; i++ {
		dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
		conn, err := cli.DialTCP(dctx, "127.0.0.1", uint16(echoPort))
		dcancel()
		if err != nil {
			t.Fatalf("session %d DialTCP: %v", i, err)
		}
		msg := []byte(fmt.Sprintf("session-%d", i))
		if _, err := conn.Write(msg); err != nil {
			t.Fatalf("session %d write: %v", i, err)
		}
		_ = conn.(interface{ CloseWrite() error }).CloseWrite()
		got, err := io.ReadAll(conn)
		if err != nil || !bytes.Equal(got, msg) {
			t.Fatalf("session %d: read %q err %v", i, got, err)
		}
		start := time.Now()
		conn.Close()
		if d := time.Since(start); d > 200*time.Millisecond {
			t.Fatalf("session %d: Close took %v (waited for a zero chunk already consumed)", i, d)
		}
		if pc, ok := conn.(*PoolConn); !ok || pc.uses != i+1 {
			t.Fatalf("session %d: not reused (conn %T)", i, conn)
		}
	}
	if n := ln.n.Load(); n != 1 {
		t.Fatalf("server accepted %d TCP connections for %d sessions; want 1", n, sessions)
	}
}
