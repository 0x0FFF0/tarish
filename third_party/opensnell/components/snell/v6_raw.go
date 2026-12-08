/*
 * This file is part of opensnell.
 * SPDX-License-Identifier: GPL-3.0-or-later
 *
 * Snell v6 "unsafe-raw" mode (snell-server v6.0.0b3 `mode = unsafe-raw`).
 * unsafe-raw disables *both* encryption and obfuscation, but keeps the v6 frame
 * structure: every frame is a cleartext 7-byte header [0x04, 0, 0, padLenBE16,
 * payLenBE16] followed by payLen plaintext payload bytes. There is no salt
 * prefix, no AEAD tag, no header-AAD, and no padding/swap (padLen is always 0).
 * A zero payLen frame is the half-close zero chunk, exactly as in v4/v6.
 *
 * The inner request/response protocol (the *Snell wrapper) rides on top
 * unchanged, so the first frame's payload is the cleartext
 * [version][cmd][clientID][host][port] request header. Validated against the
 * official snell-server v6.0.0b3 `mode = unsafe-raw`: sending the bare inner
 * header without the 0x04 frame wrapper is rejected as session error E01, while
 * the framed form below proxies cleanly.
 *
 * It is only safe inside an already-secure network (intranet, or nested under
 * another secure tunnel); on the open internet it offers no confidentiality.
 */

package snell

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
)

// rawConn wraps a transport with the v6 unsafe-raw (cleartext-framed) protocol.
type rawConn struct {
	net.Conn
	r *rawReader
	w *rawWriter
}

func newRawConn(conn net.Conn) *rawConn {
	// The writer needs no I/O or key setup, so build it up front: that keeps
	// concurrent Write / WritePacketFrame calls from racing a lazy init.
	return &rawConn{Conn: conn, w: &rawWriter{dst: conn}}
}

func (c *rawConn) Read(b []byte) (int, error) {
	if c.r == nil {
		c.r = &rawReader{src: bufio.NewReaderSize(c.Conn, 64*1024)}
	}
	return c.r.Read(b)
}

func (c *rawConn) Write(b []byte) (int, error) {
	return c.w.Write(b)
}

// WritePacketFrame writes b as a single raw frame (UDP-over-TCP datagram
// boundary preservation), matching the v4/v6 packetFrameWriter contract.
func (c *rawConn) WritePacketFrame(b []byte) (int, error) {
	if len(b) > MaxPayloadLength {
		return 0, errors.New("snell raw frame too large")
	}
	c.w.mux.Lock()
	defer c.w.mux.Unlock()
	if err := c.w.writeFrame(b); err != nil {
		return 0, err
	}
	return len(b), nil
}

// ---- reader ----

type rawReader struct {
	src io.Reader
	buf []byte
	mux sync.Mutex
}

func (r *rawReader) Read(b []byte) (int, error) {
	r.mux.Lock()
	defer r.mux.Unlock()

	if len(r.buf) == 0 {
		payload, err := r.readFrame()
		if err != nil {
			return 0, err
		}
		r.buf = payload
	}
	n := copy(b, r.buf)
	r.buf = r.buf[n:]
	return n, nil
}

func (r *rawReader) readFrame() ([]byte, error) {
	var hdr [v4HeaderPlainSize]byte
	if _, err := io.ReadFull(r.src, hdr[:]); err != nil {
		return nil, err
	}
	if hdr[0] != 4 {
		return nil, errors.New("snell raw invalid frame header")
	}
	paddingLength := int(binary.BigEndian.Uint16(hdr[3:5]))
	payloadLength := int(binary.BigEndian.Uint16(hdr[5:7]))
	if payloadLength == 0 {
		if paddingLength != 0 {
			return nil, errors.New("snell raw zero chunk with padding")
		}
		return nil, ErrZeroChunk
	}
	if paddingLength > 0 {
		if _, err := io.CopyN(io.Discard, r.src, int64(paddingLength)); err != nil {
			return nil, err
		}
	}
	payload := make([]byte, payloadLength)
	if _, err := io.ReadFull(r.src, payload); err != nil {
		return nil, err
	}
	return payload, nil
}

// ---- writer ----

type rawWriter struct {
	dst io.Writer
	mux sync.Mutex
}

func (w *rawWriter) Write(b []byte) (int, error) {
	w.mux.Lock()
	defer w.mux.Unlock()

	if len(b) == 0 {
		return 0, w.writeFrame(nil)
	}
	written := 0
	for written < len(b) {
		end := written + MaxPayloadLength
		if end > len(b) {
			end = len(b)
		}
		if err := w.writeFrame(b[written:end]); err != nil {
			return written, err
		}
		written = end
	}
	return written, nil
}

// writeFrame emits one cleartext frame: [0x04 00 00 padLen=0 payLen][payload].
// An empty payload encodes a zero chunk (header only).
func (w *rawWriter) writeFrame(payload []byte) error {
	payLen := len(payload)
	if payLen > MaxPayloadLength {
		return errors.New("snell raw frame too large")
	}
	frame := make([]byte, v4HeaderPlainSize+payLen)
	frame[0] = 4
	binary.BigEndian.PutUint16(frame[3:5], 0) // padLen always 0
	binary.BigEndian.PutUint16(frame[5:7], uint16(payLen))
	copy(frame[v4HeaderPlainSize:], payload)
	return writeFull(w.dst, frame)
}

// StreamConnRaw wraps a transport with the v6 unsafe-raw framing (client side).
func StreamConnRaw(conn net.Conn, psk []byte) *Snell {
	_ = psk // unsafe-raw uses no key material
	return &Snell{Conn: newRawConn(conn)}
}

// ServerStreamConnRaw is StreamConnRaw for the server side (reply pre-set so the
// next Read returns the client's request bytes directly).
func ServerStreamConnRaw(conn net.Conn, psk []byte) *Snell {
	s := StreamConnRaw(conn, psk)
	s.reply = true
	return s
}
