/*
 * This file is part of opensnell.
 * SPDX-License-Identifier: GPL-3.0-or-later
 *
 * Snell v6 "unshaped" mode (snell-server v6.0.0b3 `mode = unshaped`). Unshaped
 * keeps v6's crypto core — Argon2id(psk, 16-byte salt) -> AES-128-GCM with a
 * little-endian frame-counter nonce — but strips every obfuscation layer the
 * default (shaped) wire carries:
 *
 *   - the 16-byte salt is sent as a plain prefix, not scattered into a
 *     PSK-permuted R-byte region;
 *   - frames carry no random header-AAD prefix (GCM AAD is empty);
 *   - data frames carry no padding and no padding<->ciphertext swap (padLen=0).
 *
 * The result is a straight AEAD stream: [salt] then, per frame,
 * [sealed 7-byte header (padLen=0, payLen)] [sealed payload]. This is what the
 * official b3 server documents as "AES only, traffic appears completely random,
 * ~10% faster than default". The inner request/response protocol (the *Snell
 * wrapper) is unchanged, so an unshapedConn is a drop-in net.Conn just like
 * v4Conn / v6Conn.
 */

package snell

import (
	"bufio"
	"crypto/cipher"
	crand "crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
)

// unshapedConn wraps a transport with the v6 unshaped framing. Reader/writer
// initialize lazily on first use, mirroring v4Conn / v6Conn.
type unshapedConn struct {
	net.Conn
	psk []byte
	r   *unshapedReader
	w   *unshapedWriter

	wInit sync.Mutex
}

func newUnshapedConn(conn net.Conn, psk []byte) *unshapedConn {
	return &unshapedConn{Conn: conn, psk: psk}
}

func (c *unshapedConn) initReader() error {
	salt := make([]byte, v4SaltSize)
	if _, err := io.ReadFull(c.Conn, salt); err != nil {
		return err
	}
	aead, err := v6AEAD(c.psk, salt)
	if err != nil {
		return err
	}
	c.r = &unshapedReader{src: bufio.NewReaderSize(c.Conn, 64*1024), aead: aead}
	return nil
}

// ensureWriter initializes the writer exactly once. Write and WritePacketFrame
// may be called concurrently (net.Conn allows it), so the lazy init must not
// race; it stays lazy because initWriter derives the session key.
func (c *unshapedConn) ensureWriter() error {
	c.wInit.Lock()
	defer c.wInit.Unlock()
	if c.w != nil {
		return nil
	}
	return c.initWriter()
}

func (c *unshapedConn) initWriter() error {
	salt := make([]byte, v4SaltSize)
	if _, err := io.ReadFull(crand.Reader, salt); err != nil {
		return err
	}
	aead, err := v6AEAD(c.psk, salt)
	if err != nil {
		return err
	}
	c.w = &unshapedWriter{dst: c.Conn, aead: aead, salt: salt}
	return nil
}

func (c *unshapedConn) Read(b []byte) (int, error) {
	if c.r == nil {
		if err := c.initReader(); err != nil {
			return 0, err
		}
	}
	return c.r.Read(b)
}

func (c *unshapedConn) Write(b []byte) (int, error) {
	if err := c.ensureWriter(); err != nil {
		return 0, err
	}
	return c.w.Write(b)
}

// WritePacketFrame writes b as a single unshaped frame (UDP-over-TCP datagram
// boundary preservation), matching the v4/v6 packetFrameWriter contract.
func (c *unshapedConn) WritePacketFrame(b []byte) (int, error) {
	if len(b) > MaxPayloadLength {
		return 0, errors.New("snell unshaped frame too large")
	}
	if err := c.ensureWriter(); err != nil {
		return 0, err
	}
	c.w.mux.Lock()
	defer c.w.mux.Unlock()
	if err := c.w.writeFrame(b); err != nil {
		return 0, err
	}
	return len(b), nil
}

// ---- reader ----

type unshapedReader struct {
	src   io.Reader
	aead  cipher.AEAD
	rn    uint64 // gcm nonce counter
	buf   []byte
	nonce [v4NonceSize]byte
	mux   sync.Mutex
}

func (r *unshapedReader) setNonce(v uint64) []byte {
	binary.LittleEndian.PutUint64(r.nonce[:8], v)
	return r.nonce[:]
}

func (r *unshapedReader) Read(b []byte) (int, error) {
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

func (r *unshapedReader) readFrame() ([]byte, error) {
	hc := make([]byte, v4HeaderPlainSize+v6TagSize)
	if _, err := io.ReadFull(r.src, hc); err != nil {
		return nil, err
	}
	header, err := r.aead.Open(hc[:0], r.setNonce(r.rn), hc, nil)
	r.rn++
	if err != nil {
		return nil, err
	}
	if len(header) != v4HeaderPlainSize || header[0] != 4 {
		return nil, errors.New("snell unshaped invalid frame header")
	}
	paddingLength := int(binary.BigEndian.Uint16(header[3:5]))
	payloadLength := int(binary.BigEndian.Uint16(header[5:7]))
	if paddingLength != 0 {
		return nil, errors.New("snell unshaped frame carries padding")
	}
	if payloadLength == 0 {
		return nil, ErrZeroChunk
	}
	ctTag := make([]byte, payloadLength+v6TagSize)
	if _, err := io.ReadFull(r.src, ctTag); err != nil {
		return nil, err
	}
	data, err := r.aead.Open(ctTag[:0], r.setNonce(r.rn), ctTag, nil)
	r.rn++
	if err != nil {
		return nil, err
	}
	return data, nil
}

// ---- writer ----

type unshapedWriter struct {
	dst      io.Writer
	aead     cipher.AEAD
	salt     []byte
	saltSent bool
	wn       uint64 // gcm nonce counter
	nonce    [v4NonceSize]byte
	mux      sync.Mutex
}

func (w *unshapedWriter) setNonce(v uint64) []byte {
	binary.LittleEndian.PutUint64(w.nonce[:8], v)
	return w.nonce[:]
}

func (w *unshapedWriter) Write(b []byte) (int, error) {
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

// writeFrame emits one unshaped frame: [salt (first frame only)]
// [sealed 7-byte header] [sealed payload]. An empty payload encodes a zero
// chunk (header only), matching v4/v6 half-close.
func (w *unshapedWriter) writeFrame(payload []byte) error {
	payLen := len(payload)
	if payLen > MaxPayloadLength {
		return errors.New("snell unshaped frame too large")
	}

	var hdr [v4HeaderPlainSize]byte
	hdr[0] = 4
	binary.BigEndian.PutUint16(hdr[3:5], 0) // padLen always 0
	binary.BigEndian.PutUint16(hdr[5:7], uint16(payLen))
	headerCipher := w.aead.Seal(nil, w.setNonce(w.wn), hdr[:], nil)
	w.wn++

	var payloadCipher []byte
	if payLen > 0 {
		payloadCipher = w.aead.Seal(nil, w.setNonce(w.wn), payload, nil)
		w.wn++
	}

	total := len(headerCipher) + len(payloadCipher)
	if !w.saltSent {
		total += len(w.salt)
	}
	frame := make([]byte, 0, total)
	if !w.saltSent {
		frame = append(frame, w.salt...)
		w.saltSent = true
	}
	frame = append(frame, headerCipher...)
	frame = append(frame, payloadCipher...)
	return writeFull(w.dst, frame)
}

// StreamConnUnshaped wraps a transport with the v6 unshaped framing (client side).
func StreamConnUnshaped(conn net.Conn, psk []byte) *Snell {
	return &Snell{Conn: newUnshapedConn(conn, psk)}
}

// ServerStreamConnUnshaped is StreamConnUnshaped for the server side (reply pre-set).
func ServerStreamConnUnshaped(conn net.Conn, psk []byte) *Snell {
	s := StreamConnUnshaped(conn, psk)
	s.reply = true
	return s
}
