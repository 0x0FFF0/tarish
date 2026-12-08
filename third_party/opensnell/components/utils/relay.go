/*
 * This file is part of opensnell.
 * SPDX-License-Identifier: GPL-3.0-or-later
 */

package utils

import (
	"io"
	"net"
	"time"

	p "github.com/missuo/opensnell/components/utils/pool"
)

// RelayHalfClose relays between a snell client stream and an upstream TCP
// conn while honoring TCP half-close. Unlike Relay (which tears down both
// directions as soon as one finishes), when the client finishes sending —
// typically a snell zero-chunk that the caller surfaces as io.EOF, i.e. the
// client half-closed its write side after a complete request — this
// propagates a FIN to the upstream via CloseWrite and KEEPS relaying the
// upstream→client response. The relay ends when the response direction
// completes (upstream closes or the client goes away). This is what the
// official Surge client does: send request, half-close, then read the reply.
//
// It returns the response direction's copy error: nil when the upstream
// closed cleanly, otherwise the read or write error that ended it.
func RelayHalfClose(client, upstream net.Conn) error {
	done := make(chan struct{})
	go func() {
		buf := p.Get(p.RelayBufferSize)
		_, _ = io.CopyBuffer(upstream, client, buf) // client -> upstream
		_ = p.Put(buf)
		// Client is done sending (half-close or closed). Forward the FIN so
		// the upstream sees end-of-request and flushes its response, but do
		// NOT cancel the response direction.
		if cw, ok := upstream.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		} else {
			_ = upstream.SetReadDeadline(time.Now())
		}
		close(done)
	}()

	// upstream -> client (response). Read in the official server's 256 KiB
	// batches. The wrappers hide TCPConn.WriteTo / ReaderFrom: without them
	// io.CopyBuffer delegates to the conn's own copy loop and silently reads
	// 32 KiB at a time, ignoring buf.
	buf := p.Get(p.UpstreamReadSize)
	_, respErr := io.CopyBuffer(writerOnly{client}, readerOnly{upstream}, buf)
	_ = p.Put(buf)
	// Response direction finished (upstream closed or client write failed).
	// Unblock the client→upstream copy if it's still running, then wait.
	_ = client.SetReadDeadline(time.Now())
	<-done
	_ = client.SetReadDeadline(time.Time{})
	return respErr
}

// readerOnly / writerOnly strip every method but Read / Write so io.CopyBuffer
// cannot take the WriterTo / ReaderFrom shortcut and really uses its buffer.
type readerOnly struct{ io.Reader }
type writerOnly struct{ io.Writer }

// Relay bidirectionally copies between left and right until either side
// returns. The first side to finish forces the other to stop by setting an
// immediate read deadline.
func Relay(left, right net.Conn) (el, er error) {
	ch := make(chan error, 2)

	go func() {
		buf := p.Get(p.RelayBufferSize)
		_, err := io.CopyBuffer(left, right, buf)
		_ = p.Put(buf)
		_ = left.SetReadDeadline(time.Now())
		ch <- err
	}()

	buf := p.Get(p.RelayBufferSize)
	_, el = io.CopyBuffer(right, left, buf)
	_ = p.Put(buf)
	_ = right.SetReadDeadline(time.Now())
	er = <-ch

	if err, ok := el.(net.Error); ok && err.Timeout() {
		el = nil
	}
	if err, ok := er.(net.Error); ok && err.Timeout() {
		er = nil
	}
	return
}
