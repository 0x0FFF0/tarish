/*
 * This file is part of opensnell.
 * SPDX-License-Identifier: GPL-3.0-or-later
 *
 * Snell v6 transport. v6 keeps the v4/v5 *inner* request/response protocol
 * (the [version][cmd][clientID][host][port] header, the ResponseTunnel byte,
 * zero-chunk half-close) unchanged, and only replaces the outer AEAD framing
 * with a PSK-derived "protocol profile" (see v6_profile.go):
 *
 *   - The 16-byte AEAD salt is scattered into an R-byte region on the wire via
 *     a profile permutation + mask, instead of being sent as a plain prefix.
 *   - Every frame is preceded by HeaderAADLen(k) random bytes that serve as the
 *     GCM AAD of a 7-byte frame header (padLen, payLen).
 *   - Data frames may interleave padding with the ciphertext via a periodic
 *     byte swap. We *emit* padLen=0 (no padding/swap), which interoperates with
 *     the official server and Surge; we *decode* any interleave by brute-forcing
 *     the swap family (unswapV6) since GCM authentication makes it unambiguous.
 *
 * Because the inner protocol is identical, a v6Conn is a drop-in net.Conn under
 * the same *Snell wrapper, WriteHeader, and server handleRequest used for v4/v5.
 */

package snell

import (
	"bufio"
	"crypto/cipher"
	crand "crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"net"
	"os"
	"sync"
	"time"
)

var v6DebugPadLen = os.Getenv("V6_DEBUG_PADLEN") != ""

const v6TagSize = 16

// v6AEAD derives the AES-128-GCM AEAD for a v6 (salt) — identical KDF to v4/v5.
func v6AEAD(psk, salt []byte) (cipher.AEAD, error) {
	return aesGCM(snellKDF(psk, salt, 16))
}

// v6Conn wraps a transport (raw TCP or obfs-wrapped) with the Snell v6 outer
// framing. Reader/writer initialize lazily on first use, mirroring v4Conn.
type v6Conn struct {
	net.Conn
	psk  []byte
	prof *V6Profile
	perm []int
	mask []byte
	r    *v6Reader
	w    *v6Writer

	wInit sync.Mutex
}

func newV6Conn(conn net.Conn, psk []byte, prof *V6Profile, perm []int, mask []byte) *v6Conn {
	return &v6Conn{Conn: conn, psk: psk, prof: prof, perm: perm, mask: mask}
}

func (c *v6Conn) initReader() error {
	region := make([]byte, c.prof.R)
	if _, err := io.ReadFull(c.Conn, region); err != nil {
		return err
	}
	salt := c.prof.GatherSalt(region, c.perm, c.mask)
	aead, err := v6AEAD(c.psk, salt)
	if err != nil {
		return err
	}
	c.r = &v6Reader{src: bufio.NewReaderSize(c.Conn, 64*1024), aead: aead, prof: c.prof}
	return nil
}

// ensureWriter initializes the writer exactly once. Write and WritePacketFrame
// may be called concurrently (net.Conn allows it), so the lazy init must not
// race; it stays lazy because initWriter derives the session key.
func (c *v6Conn) ensureWriter() error {
	c.wInit.Lock()
	defer c.wInit.Unlock()
	if c.w != nil {
		return nil
	}
	return c.initWriter()
}

func (c *v6Conn) initWriter() error {
	salt := make([]byte, v4SaltSize)
	if _, err := io.ReadFull(crand.Reader, salt); err != nil {
		return err
	}
	region := make([]byte, c.prof.R)
	if _, err := io.ReadFull(crand.Reader, region); err != nil {
		return err
	}
	c.prof.ScatterSalt(region, salt, c.perm, c.mask)
	aead, err := v6AEAD(c.psk, salt)
	if err != nil {
		return err
	}
	c.w = &v6Writer{dst: c.Conn, aead: aead, prof: c.prof, region: region}
	return nil
}

func (c *v6Conn) Read(b []byte) (int, error) {
	if c.r == nil {
		if err := c.initReader(); err != nil {
			return 0, err
		}
	}
	return c.r.Read(b)
}

func (c *v6Conn) Write(b []byte) (int, error) {
	if err := c.ensureWriter(); err != nil {
		return 0, err
	}
	return c.w.Write(b)
}

// WritePacketFrame writes b as a single v6 frame (UDP-over-TCP datagram
// boundary preservation), matching the v4 packetFrameWriter contract.
func (c *v6Conn) WritePacketFrame(b []byte) (int, error) {
	if len(b) > MaxPayloadLength {
		return 0, errors.New("snell v6 frame too large")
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

type v6Reader struct {
	src   io.Reader
	aead  cipher.AEAD
	prof  *V6Profile
	rn    uint64 // gcm nonce counter
	k     uint32 // header frame index (for header-AAD length)
	buf   []byte
	rdHdr []byte // reused header-AAD scratch
	rdHC  []byte // reused sealed-header scratch
	rdPad []byte // reused padding scratch
	rdCt  []byte // reused ciphertext+tag scratch
	rdOut []byte // reused decrypted-payload buffer (held in buf until drained)
	nonce [v4NonceSize]byte
	mux   sync.Mutex
}

func (r *v6Reader) setNonce(v uint64) []byte {
	binary.LittleEndian.PutUint64(r.nonce[:8], v)
	return r.nonce[:]
}

// v6grow returns buf resized to n, reallocating only when its capacity is short.
func v6grow(buf []byte, n int) []byte {
	if cap(buf) < n {
		return make([]byte, n)
	}
	return buf[:n]
}

func (r *v6Reader) Read(b []byte) (int, error) {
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

func (r *v6Reader) readFrame() ([]byte, error) {
	hlen := r.prof.HeaderAADLen(r.k)
	r.rdHdr = v6grow(r.rdHdr, hlen)
	hbuf := r.rdHdr
	if _, err := io.ReadFull(r.src, hbuf); err != nil {
		return nil, err
	}
	r.rdHC = v6grow(r.rdHC, v4HeaderPlainSize+v6TagSize)
	hc := r.rdHC
	if _, err := io.ReadFull(r.src, hc); err != nil {
		return nil, err
	}
	header, err := r.aead.Open(hc[:0], r.setNonce(r.rn), hc, hbuf)
	r.rn++
	if err != nil {
		return nil, err
	}
	if len(header) != v4HeaderPlainSize || header[0] != 4 {
		return nil, errors.New("snell v6 invalid frame header")
	}
	r.k++

	paddingLength := int(binary.BigEndian.Uint16(header[3:5]))
	payloadLength := int(binary.BigEndian.Uint16(header[5:7]))
	if payloadLength == 0 {
		// The official snell-server v6.0.0 and the Surge client pad zero-chunk
		// (half-close) frames: [hAAD][sealed header padLen=N,payLen=0][N padding
		// bytes], with no sealed payload and only the header consuming a nonce.
		// Consume and discard that padding so the stream stays frame-aligned —
		// rejecting it (as earlier revisions did) broke reuse against the
		// official server and dropped Surge reuse connections after one session.
		if paddingLength > 0 {
			r.rdPad = v6grow(r.rdPad, paddingLength)
			if _, err := io.ReadFull(r.src, r.rdPad); err != nil {
				return nil, err
			}
		}
		return nil, ErrZeroChunk
	}
	if v6DebugPadLen && r.prof.shape != nil {
		k := r.k - 1
		sh := r.prof.shape
		base := 0
		if sh.padGated(k, payloadLength) {
			base = reduce(r.prof.shapeStream(domPayloadPadding, k, uint32(payloadLength)), sh.padLo, sh.padHi)
		}
		ovh := hlen + (v4HeaderPlainSize + v6TagSize) + payloadLength + v6TagSize
		if k == 0 {
			ovh += r.prof.R
		}
		pred := r.prof.padLenFor(sh, k, payloadLength, hlen, k == 0)
		fmt.Fprintf(os.Stderr, "V6RX k=%d payLen=%d padLen=%d pred=%d base=%d ovh=%d match=%v\n", k, payloadLength, paddingLength, pred, base, ovh, pred == paddingLength)
	}
	r.rdPad = v6grow(r.rdPad, paddingLength)
	pad := r.rdPad
	if _, err := io.ReadFull(r.src, pad); err != nil {
		return nil, err
	}
	r.rdCt = v6grow(r.rdCt, payloadLength+v6TagSize)
	ctTag := r.rdCt
	if _, err := io.ReadFull(r.src, ctTag); err != nil {
		return nil, err
	}
	nonce := r.setNonce(r.rn)
	r.rn++
	// Fast path: the peer derives the same swap from the PSK, so apply the exact
	// (multi-round) interleave in place (swapData is its own inverse). On auth
	// failure, revert the swap and fall back to the brute-force decoder (covers
	// padLen=0 / other peers). The exact path holds for multi-round swaps the
	// single-swap brute can't express.
	if r.prof.shape != nil {
		r.prof.shape.swapData(pad, ctTag, r.k-1)
		if d, e := r.aead.Open(r.rdOut[:0], nonce, ctTag, pad); e == nil {
			r.rdOut = d
			return d, nil
		}
		r.prof.shape.swapData(pad, ctTag, r.k-1) // revert: swapData is its own inverse
	}
	data := unswapV6(r.aead, nonce, pad, ctTag)
	if data == nil {
		return nil, errors.New("snell v6 data frame authentication failed")
	}
	return data, nil
}

// unswapV6 recovers a v6 data frame's plaintext. The frame interleaves the
// padding (which becomes the GCM AAD) with the ciphertext+tag. Reverse-
// engineering of snell-server v6.0.0b1 / a live Surge v6 client showed the
// interleave is a *periodic single-byte swap*: pad[i] <-> ct[i] for i ≡ phi
// (mod P), where (P, phi) are profile/length-derived. GCM authentication makes
// the right transform unambiguous, so we brute it: no-swap, then the periodic
// family, then the legacy even-block family (a few hundred cheap opens).
// Returns nil if nothing authenticates.
func unswapV6(aead cipher.AEAD, nonce, pad, ctTag []byte) []byte {
	// padLen==0 (what opensnell emits) and the general no-swap case.
	if d, e := aead.Open(nil, nonce, ctTag, pad); e == nil {
		return d
	}
	lim := len(ctTag)
	if len(pad) < lim {
		lim = len(pad)
	}
	// periodic single-byte swap
	for p := 1; p <= lim; p++ {
		for phi := 0; phi < p; phi++ {
			pd := append([]byte(nil), pad...)
			cc := append([]byte(nil), ctTag...)
			for i := phi; i < lim; i += p {
				pd[i], cc[i] = cc[i], pd[i]
			}
			if d, e := aead.Open(nil, nonce, cc, pd); e == nil {
				return d
			}
		}
	}
	// legacy even-block swap (block size bs, swapping the even- or odd-indexed
	// blocks per parity)
	for bs := 1; bs <= 64; bs++ {
		for par := 0; par < 2; par++ {
			pd := append([]byte(nil), pad...)
			cc := append([]byte(nil), ctTag...)
			swapBlocksParity(pd, cc, bs, par)
			if d, e := aead.Open(nil, nonce, cc, pd); e == nil {
				return d
			}
		}
	}
	return nil
}

// swapBlocksParity swaps full blocks of size bs between padding and ct, taking
// blocks at even (par==0) or odd (par==1) block index, over the common prefix.
func swapBlocksParity(padding, ct []byte, bs, par int) {
	lim := len(padding)
	if len(ct) < lim {
		lim = len(ct)
	}
	for i := par * bs; i+bs <= lim; i += 2 * bs {
		for x := 0; x < bs; x++ {
			padding[i+x], ct[i+x] = ct[i+x], padding[i+x]
		}
	}
}

// ---- writer ----

type v6Writer struct {
	dst      io.Writer
	aead     cipher.AEAD
	prof     *V6Profile
	region   []byte
	saltSent bool
	wn       uint64      // gcm nonce counter
	k        uint32      // header frame index
	frameBuf []byte      // reused per-frame scratch (zero-alloc steady state)
	rng      *mrand.Rand // per-connection frame-size jitter (see frameSizes)
	nonce    [v4NonceSize]byte
	mux      sync.Mutex

	// Official chunk-policy state (per direction, mirrors the official writer
	// object: ramp value, last-activity clock). Mirrored from v6.0.0.
	chunkRamp    uint32
	chunkTouched bool
	lastChunk    time.Time
}

// setNonce writes the little-endian counter into the writer's reused nonce
// buffer and returns it. Bytes [8:12] stay zero (set once at struct init).
func (w *v6Writer) setNonce(v uint64) []byte {
	binary.LittleEndian.PutUint64(w.nonce[:8], v)
	return w.nonce[:]
}

func (w *v6Writer) Write(b []byte) (int, error) {
	w.mux.Lock()
	defer w.mux.Unlock()

	if len(b) == 0 {
		// The zero chunk goes through the chunk loop like a one-frame write:
		// idle check, stamp and one ramp step. Measured live on reuse: without
		// the step, the next session's first data frame is one step short of
		// the official server's.
		if w.prof.ChunkModeled {
			w.chunkTouch()
			w.chunkAdvance()
		}
		return 0, w.writeFrame(nil)
	}
	if w.prof.ChunkModeled {
		// Official per-frame payload sizing: 重放 v6.0.0 的 write pipeline
		// (FUN_0013cd70 chunk loop + FUN_0013a680/0x13a770 ramp), including the
		// idle-reset ramp, the frame-0 clamp and the per-frame ramp step.
		w.chunkTouch()
		written := 0
		rem := len(b)
		frames := 0
		for rem > 0 {
			cap := w.chunkNextCap()
			if w.k == 0 && cap > int(w.prof.ChunkFirst) {
				cap = int(w.prof.ChunkFirst)
			}
			n := cap
			if n > rem {
				n = rem
			}
			if err := w.writeFrame(b[written : written+n]); err != nil {
				return written, err
			}
			written += n
			rem -= n
			frames++
		}
		// A write the official server splits into two or more frames advances
		// the ramp one extra chunk-step once it is done; a single-frame write
		// does not. Measured live against v6.0.0 (burst-sequence probes on mode
		// 0 and mode 2 PSKs): without this the frame after every multi-frame
		// batch is one step short while the ramp is still climbing.
		if frames >= 2 {
			w.chunkAdvance()
		}
		return written, nil
	}
	if w.rng == nil {
		var seed [32]byte
		if _, err := io.ReadFull(crand.Reader, seed[:]); err != nil {
			return 0, err
		}
		w.rng = mrand.New(mrand.NewChaCha8(seed))
	}
	hi := w.prof.frameCap
	if hi <= 0 || hi > MaxPayloadLength {
		hi = MaxPayloadLength
	}
	written := 0
	for _, size := range frameSizes(len(b), hi/2, hi, w.rng.IntN) {
		if err := w.writeFrame(b[written : written+size]); err != nil {
			return written, err
		}
		written += size
	}
	return written, nil
}

// chunkNextCap mirrors the official FUN_0013a680/FUN_0013a770 pair: pick the
// next frame's payload cap from the chunk-policy mode, then advance the ramp by
// chunk-step. The ramp value feeds the mode-1 bucket pick and mode-2 jitter as
// the PRF's ctr argument, the frame index as its salt32 (see shapeStream).
func (w *v6Writer) chunkNextCap() int {
	p := w.prof
	cur := int(w.chunkRamp)
	if cur <= 0 {
		cur = int(p.ChunkInitial)
		w.chunkRamp = uint32(cur)
	}
	cap := cur
	switch p.ChunkMode {
	case 1:
		// Official prf call: prf(chunk-bucket-sel, x=frame k, y=ramp); in our
		// shapeStream terms that is salt32 = frame index, ctr = ramp.
		idx := int(p.shapeStream(38, w.k, uint32(cur)) % 8)
		cap = int(p.ChunkBucket[idx])
	case 2:
		js := int(p.ChunkJitter)
		d := int(p.shapeStream(39, w.k, uint32(cur))%uint32(2*js+1)) - js
		cap = cur + d
		if cap < 0x40 {
			cap = 0x40
		}
	}
	if cap < 0x40 {
		cap = 0x40
	}
	if cap > int(p.ChunkMax) {
		cap = int(p.ChunkMax)
	}
	w.chunkAdvance()
	return cap
}

// chunkTouch applies the idle reset (the ramp restarts at chunk-initial after
// IdleReset seconds without a write) and stamps the write time.
func (w *v6Writer) chunkTouch() {
	now := time.Now()
	if !w.chunkTouched {
		w.chunkTouched = true
		w.chunkRamp = uint32(w.prof.ChunkInitial)
	} else if w.lastChunk.Add(time.Duration(w.prof.IdleReset) * time.Second).Before(now) {
		w.chunkRamp = uint32(w.prof.ChunkInitial)
	}
	w.lastChunk = now
}

// chunkAdvance steps the ramp by chunk-step, clamped to chunk-max.
func (w *v6Writer) chunkAdvance() {
	r := w.chunkRamp + uint32(w.prof.ChunkStep)
	if r > uint32(w.prof.ChunkMax) {
		r = uint32(w.prof.ChunkMax)
	}
	w.chunkRamp = r
}

// frameSizes splits n streamed payload bytes into frames whose sizes are drawn
// from [lo, hi], with hi the per-PSK cap. It replaces a greedy fill to
// MaxPayloadLength, which turned every 32 KiB relay buffer into
// "16383, 16383, 2": a repeating sub-100-byte mid-stream frame the official v6
// server never emits. A plain even split would only trade that for a fixed
// "10923, 10923, 10922" repeat, so sizes are randomized within the band instead.
// The official's exact chunk-* policy is not reproduced (see
// docs/snell-v6-wire.md); this keeps frames in its observed size band without a
// fixed signature.
//
// Guarantees: sizes sum to n; each is in [1, hi]; when n >= lo every size is
// >= lo, so no tiny trailer. intn(k) must return a value in [0, k).
func frameSizes(n, lo, hi int, intn func(int) int) []int {
	if n <= 0 {
		return nil
	}
	if hi > MaxPayloadLength {
		hi = MaxPayloadLength
	}
	if hi < 1 {
		hi = 1
	}
	// The remainder adjustment below needs lo <= hi/2 so that both pieces of a
	// final split fit in [lo, hi].
	if lo > hi/2 {
		lo = hi / 2
	}
	if lo < 1 {
		lo = 1
	}
	var sizes []int
	for rem := n; rem > 0; {
		if rem <= hi {
			sizes = append(sizes, rem)
			break
		}
		size := lo + intn(hi-lo+1)
		// Never leave a remainder smaller than lo. Here hi < rem < size+lo, so
		// rem-lo lies in (hi-lo, hi) and both pieces end up in [lo, hi].
		if rem-size < lo {
			size = rem - lo
		}
		sizes = append(sizes, size)
		rem -= size
	}
	return sizes
}

// writeFrame emits one v6 frame: [region (first frame only)] [headerAAD]
// [sealed 7-byte header] [padding] [sealed payload]. An empty payload encodes a
// zero chunk (header only), matching v4's half-close. opensnell emits the full
// PSK-derived padding + swap (see v6_shape.go), byte-identical to the official
// server.
//
// Hot path: the whole frame is built in one reused per-writer buffer and the
// header/payload are sealed *in place* (GCM Seal into dst = frame[off:off],
// which aliases the plaintext start, so no panic and no allocation). Steady
// state is zero allocations — no per-frame make()/Seal(nil)/append copies.
func (w *v6Writer) writeFrame(payload []byte) error {
	payLen := len(payload)
	if payLen > MaxPayloadLength {
		return errors.New("snell v6 frame too large")
	}
	if v6DebugPadLen && w.prof.ChunkModeled {
		fmt.Fprintf(os.Stderr, "V6TX k=%d payLen=%d ramp=%d mode=%d max=%d step=%d first=%d bucket=%v\n",
			w.k, payLen, w.chunkRamp, w.prof.ChunkMode, w.prof.ChunkMax, w.prof.ChunkStep, w.prof.ChunkFirst, w.prof.ChunkBucket)
	}
	hAADlen := w.prof.HeaderAADLen(w.k)
	padLen := 0
	if w.prof.shape != nil {
		// Shape both data frames and zero-chunk (half-close) frames. padLenFor
		// drops the data tag from the overhead when payLen == 0, reproducing the
		// official server's padded half-close frame.
		padLen = w.prof.padLenFor(w.prof.shape, w.k, payLen, hAADlen, !w.saltSent)
	}

	regionLen := 0
	if !w.saltSent {
		regionLen = len(w.region)
	}
	sealedPayloadLen := 0
	if payLen > 0 {
		sealedPayloadLen = payLen + v6TagSize
	}
	total := regionLen + hAADlen + (v4HeaderPlainSize + v6TagSize) + padLen + sealedPayloadLen
	if cap(w.frameBuf) < total {
		w.frameBuf = make([]byte, total)
	}
	frame := w.frameBuf[:total]

	off := 0
	if !w.saltSent {
		copy(frame[off:], w.region)
		off += regionLen
		w.saltSent = true
	}

	// header-AAD: random filler (the peer reads it off the wire as the GCM AAD —
	// any bytes interoperate, so content is anti-fingerprint only).
	hAAD := frame[off : off+hAADlen]
	if _, err := io.ReadFull(crand.Reader, hAAD); err != nil {
		return err
	}
	off += hAADlen

	// sealed 7-byte header (padLen, payLen), sealed in place with hAAD as AAD.
	hdr := frame[off : off+v4HeaderPlainSize]
	hdr[0], hdr[1], hdr[2] = 4, 0, 0
	binary.BigEndian.PutUint16(hdr[3:5], uint16(padLen))
	binary.BigEndian.PutUint16(hdr[5:7], uint16(payLen))
	w.aead.Seal(frame[off:off], w.setNonce(w.wn), hdr, hAAD)
	w.wn++
	off += v4HeaderPlainSize + v6TagSize

	// Padding block. Present on data frames and on padded zero-chunk frames; a
	// zero chunk has padding but no sealed payload (only the header was sealed,
	// consuming a single nonce).
	if padLen > 0 {
		w.prof.padBytes(frame[off : off+padLen])
	}
	padding := frame[off : off+padLen]
	off += padLen
	if payLen > 0 {
		// Payload sealed in place with the padding as GCM AAD; then padding and
		// ciphertext are interleaved (swapData) — the receiver inverts the swap
		// and authenticates with the recovered padding.
		payOff := off
		copy(frame[payOff:payOff+payLen], payload)
		w.aead.Seal(frame[payOff:payOff], w.setNonce(w.wn), frame[payOff:payOff+payLen], padding)
		w.wn++
		if padLen > 0 {
			w.prof.shape.swapData(padding, frame[payOff:payOff+sealedPayloadLen], w.k)
		}
		off += sealedPayloadLen
	}
	w.k++

	return writeFull(w.dst, frame)
}
