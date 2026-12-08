/*
 * This file is part of opensnell.
 * SPDX-License-Identifier: GPL-3.0-or-later
 */

package snell

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"
)

// TestSocksUDPRelayRestricted runs a SOCKS5 UDP ASSOCIATE through the client and
// checks that the relay answers the client that opened the association, while
// a datagram from another source is dropped instead of being relayed or
// hijacking the reply address.
func TestSocksUDPRelayRestricted(t *testing.T) {
	psk := "socks-udp-restricted-psk-0123456789"
	echo := startUDPEcho(t)
	serverAddr := startModeServer(t, psk, ModeDefault)

	cli, err := NewClient(ClientConfig{Server: serverAddr, PSK: psk, Version: "v6"}, discardLogger())
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("pick port: %v", err)
	}
	socksAddr := probe.Addr().String()
	probe.Close()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = cli.ServeSOCKS5(ctx, socksAddr) }()

	var ctrl net.Conn
	for i := 0; i < 50; i++ {
		if ctrl, err = net.Dial("tcp", socksAddr); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("dial socks: %v", err)
	}
	defer ctrl.Close()
	_ = ctrl.SetDeadline(time.Now().Add(5 * time.Second))

	// Greeting (no auth) and UDP ASSOCIATE with an unspecified client address.
	if _, err := ctrl.Write([]byte{5, 1, 0}); err != nil {
		t.Fatalf("greet: %v", err)
	}
	if _, err := io.ReadFull(ctrl, make([]byte, 2)); err != nil {
		t.Fatalf("greet reply: %v", err)
	}
	if _, err := ctrl.Write([]byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
		t.Fatalf("associate: %v", err)
	}
	rep := make([]byte, 10)
	if _, err := io.ReadFull(ctrl, rep); err != nil {
		t.Fatalf("associate reply: %v", err)
	}
	if rep[1] != 0 || rep[3] != 1 {
		t.Fatalf("unexpected associate reply %v", rep)
	}
	relay := &net.UDPAddr{IP: net.IP(rep[4:8]), Port: int(binary.BigEndian.Uint16(rep[8:10]))}
	if !relay.IP.Equal(net.IPv4(127, 0, 0, 1)) {
		t.Fatalf("relay bound to %v; want the control connection's local IP 127.0.0.1", relay.IP)
	}

	packet := func(payload []byte) []byte {
		p := []byte{0, 0, 0, 1}
		p = append(p, echo.IP.To4()...)
		p = binary.BigEndian.AppendUint16(p, uint16(echo.Port))
		return append(p, payload...)
	}
	recv := func(c *net.UDPConn, wait time.Duration) []byte {
		_ = c.SetReadDeadline(time.Now().Add(wait))
		b := make([]byte, 2048)
		n, err := c.Read(b)
		if err != nil || n < 10 {
			return nil
		}
		return b[10:n] // strip RSV RSV FRAG ATYP(1) IPv4(4) PORT(2)
	}

	owner, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("owner udp: %v", err)
	}
	defer owner.Close()
	if _, err := owner.WriteToUDP(packet([]byte("ping")), relay); err != nil {
		t.Fatalf("owner send: %v", err)
	}
	if got := recv(owner, 3*time.Second); !bytes.Equal(got, []byte("ping")) {
		t.Fatalf("owner reply = %q; want \"ping\"", got)
	}

	// A second source on the same host must not be able to use the relay or
	// take over the reply address.
	other, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("other udp: %v", err)
	}
	defer other.Close()
	if _, err := other.WriteToUDP(packet([]byte("evil")), relay); err != nil {
		t.Fatalf("other send: %v", err)
	}
	if got := recv(other, 500*time.Millisecond); got != nil {
		t.Fatalf("relay answered a foreign source: %q", got)
	}
	if got := recv(owner, 500*time.Millisecond); got != nil {
		t.Fatalf("relay forwarded a foreign datagram to the owner: %q", got)
	}

	// The owner still works afterwards.
	if _, err := owner.WriteToUDP(packet([]byte("again")), relay); err != nil {
		t.Fatalf("owner resend: %v", err)
	}
	if got := recv(owner, 3*time.Second); !bytes.Equal(got, []byte("again")) {
		t.Fatalf("owner reply after foreign packet = %q; want \"again\"", got)
	}
}
