/*
 * This file is part of opensnell.
 * SPDX-License-Identifier: GPL-3.0-or-later
 */

package socks5

import (
	"bytes"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

// runHandshake drives ServerHandshake on the server end of a real loopback TCP
// connection (a real LocalAddr is needed: the CONNECT reply embeds it) while a
// test "client" writes the supplied SOCKS5 bytes and reads the server's
// replies. It returns the bytes the server sent back and the handshake result.
func runHandshake(t *testing.T, auth Authenticator, clientToServer []byte) (serverReplies []byte, addr Addr, cmd Command, err error) {
	t.Helper()
	ln, lerr := net.Listen("tcp", "127.0.0.1:0")
	if lerr != nil {
		t.Fatalf("listen: %v", lerr)
	}
	defer ln.Close()

	type res struct {
		addr Addr
		cmd  Command
		err  error
	}
	done := make(chan res, 1)
	go func() {
		sconn, aerr := ln.Accept()
		if aerr != nil {
			done <- res{err: aerr}
			return
		}
		a, c, e := ServerHandshake(sconn, auth)
		sconn.Close()
		done <- res{a, c, e}
	}()

	cconn, derr := net.Dial("tcp", ln.Addr().String())
	if derr != nil {
		t.Fatalf("dial: %v", derr)
	}
	defer cconn.Close()

	go func() { _, _ = cconn.Write(clientToServer) }()
	_ = cconn.SetReadDeadline(time.Now().Add(2 * time.Second))
	serverReplies, _ = io.ReadAll(cconn)

	select {
	case r := <-done:
		return serverReplies, r.addr, r.cmd, r.err
	case <-time.After(2 * time.Second):
		t.Fatal("handshake did not complete")
		return nil, nil, 0, nil
	}
}

// connectReq is a CONNECT to 1.2.3.4:80 (ATYP=IPv4).
var connectReq = []byte{5, CmdConnect, 0, AtypIPv4, 1, 2, 3, 4, 0, 80}

func TestNoAuthOffersMethodZero(t *testing.T) {
	// Client offers only no-auth; server (auth=nil) accepts and proceeds.
	script := append([]byte{5, 1, AuthNoAuth}, connectReq...)
	replies, addr, cmd, err := runHandshake(t, nil, script)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if cmd != CmdConnect {
		t.Fatalf("cmd = %d, want CONNECT", cmd)
	}
	if addr.String() != "1.2.3.4:80" {
		t.Fatalf("addr = %s, want 1.2.3.4:80", addr.String())
	}
	if len(replies) < 2 || replies[0] != 5 || replies[1] != AuthNoAuth {
		t.Fatalf("method reply = %v, want [5 0]", replies[:min(2, len(replies))])
	}
}

func TestUserPassSuccess(t *testing.T) {
	auth := UserPass{Username: "alice", Password: "s3cret"}
	// greeting offering user/pass, then RFC1929 creds, then CONNECT.
	script := []byte{5, 1, AuthUserPass}
	script = append(script, authUserPassVer, 5, 'a', 'l', 'i', 'c', 'e', 6, 's', '3', 'c', 'r', 'e', 't')
	script = append(script, connectReq...)

	replies, _, cmd, err := runHandshake(t, auth, script)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if cmd != CmdConnect {
		t.Fatalf("cmd = %d, want CONNECT", cmd)
	}
	// replies: method selection [5 2] then auth status [1 0] then CONNECT reply.
	if !bytes.HasPrefix(replies, []byte{5, AuthUserPass, authUserPassVer, 0}) {
		t.Fatalf("replies prefix = %v, want [5 2 1 0]...", replies[:min(4, len(replies))])
	}
}

func TestUserPassWrongCredential(t *testing.T) {
	auth := UserPass{Username: "alice", Password: "s3cret"}
	script := []byte{5, 1, AuthUserPass}
	script = append(script, authUserPassVer, 5, 'a', 'l', 'i', 'c', 'e', 3, 'b', 'a', 'd')
	script = append(script, connectReq...) // should never be read

	replies, _, _, err := runHandshake(t, auth, script)
	if !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("err = %v, want ErrAuthFailed", err)
	}
	if !bytes.HasPrefix(replies, []byte{5, AuthUserPass, authUserPassVer, 1}) {
		t.Fatalf("replies prefix = %v, want [5 2 1 1]", replies[:min(4, len(replies))])
	}
}

func TestUserPassClientOffersNoAuthOnly(t *testing.T) {
	// Auth required but client only offers no-auth: rejected with 0xff.
	auth := UserPass{Username: "alice", Password: "s3cret"}
	script := append([]byte{5, 1, AuthNoAuth}, connectReq...)

	replies, _, _, err := runHandshake(t, auth, script)
	if !errors.Is(err, ErrAuthNoAcceptable) {
		t.Fatalf("err = %v, want ErrAuthNoAcceptable", err)
	}
	if !bytes.Equal(replies, []byte{5, AuthNoAcceptable}) {
		t.Fatalf("replies = %v, want [5 255]", replies)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
