/*
 * This file is part of opensnell.
 * SPDX-License-Identifier: GPL-3.0-or-later
 *
 * Snell v6 encoder traffic-shaping — the PSK-derived per-frame padding length,
 * write-target sizing, deterministic padding bytes, and padding<->ciphertext
 * swap. Reverse-engineered from snell-server v6.0.0b1 (GDB on the unpacked
 * binary) and validated bit-exact: a from-scratch computation reproduces the
 * official server's padLen/write_target for every frame. See docs/snell-v6-wire.md.
 *
 * Every parameter is a closed-form reduce(PRF(label,…)). PRF(label,a,b) =
 * bswap32(LE32(BLAKE2b_keyed(seed, label || be32(a) || be32(b))[0:4])); the
 * "builder" form is PRF(label, 0, x); the "stream" form is PRF(label, x, y).
 */

package snell

import (
	"encoding/binary"

	"golang.org/x/crypto/blake2b"
)

// padKeystreamBlock returns the 32-byte BLAKE2b block of the padding keystream
// for (padLen, ctr): blake2b_keyed(seed, "padding" || be32(padLen) || be32(ctr)).
func (p *V6Profile) padKeystreamBlock(padLen, ctr uint32) [32]byte {
	h, _ := blake2b.New256(p.seed)
	h.Write([]byte("padding"))
	var b [8]byte
	binary.BigEndian.PutUint32(b[0:], padLen)
	binary.BigEndian.PutUint32(b[4:], ctr)
	h.Write(b[:])
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

const (
	v6PadCap = 730 // pad-hi clamp
	v6D5     = 8   // write-next bucket count
)

// v6Shape holds the per-deployment shaping scalars derived from the PSK.
type v6Shape struct {
	padLo, padHi          int
	padCount, padInterval int
	smallLimit            int
	e6, fa                int
	e8, d6                [v6D5]int

	// writeMode (PRF(write-policy)%3) selects the write-target bucket policy:
	// 0/1 use the plain bucket; 2 jitters the bucket by a per-frame signed offset
	// in [-writeJitter, +writeJitter]. writeJitter = W = reduce(PRF(32), 8, 96).
	writeMode   int
	writeJitter int
	swapMode    int // PRF(mix-mode)%3; 1 = block, 0/2 = periodic
	swapRounds  int
	swapBlock   int
	swapP4a     int
	swapOff     int

	// swapPhase, when set, supplies the mode-2 per-round phase: phi =
	// (swapPhase(round, frame) + swapOff) mod P (vs mode-0's plain swapOff mod
	// P). In b2 this is v6b2PrfBase(base_field(3), 3, round, frame). nil ⇒ mode 2
	// degrades to the plain periodic swap (mode-0 behaviour).
	swapPhase func(round, frame uint32) uint32

	// gateByFrame selects the b2 padding gate (interval test on the frame index
	// k) vs the b1 gate (interval test on payLen). Set by deriveV6b2Shape.
	gateByFrame bool
}

// deriveShape computes the shaping scalars from the profile seed.
func (p *V6Profile) deriveShape() *v6Shape {
	s := &v6Shape{}
	s.padLo = reduce(p.prfBuilder("pad-min", 0), 24, 160)
	s.padHi = s.padLo + reduce(p.prfBuilder("pad-max", 0), 160, 960)
	if s.padHi > v6PadCap {
		s.padHi = v6PadCap
	}
	if s.padLo > s.padHi {
		s.padLo = s.padHi
	}
	s.padCount = reduce(p.prfBuilder("pad-count", 0), 2, 8)
	s.padInterval = reduce(p.prfBuilder("pad-interval", 0), 2, 11)
	s.smallLimit = reduce(p.prfBuilder("small-limit", 0), 96, 768)
	s.e6 = reduce(p.prfBuilder("write-first", 0), 4, 8)
	s.fa = reduce(p.prfBuilder("write-policy", 0x504C), 8, 48)
	for i := 0; i < v6D5; i++ {
		s.e8[i] = reduce(p.prfBuilder("write-seq", uint32(i)), 360, 1460)
		s.d6[i] = reduce(p.prfBuilder("write-bucket", uint32(i)), 320, 1460)
	}
	s.swapMode = int(p.prfBuilder("mix-mode", 0) % 3)
	s.swapRounds = reduce(p.prfBuilder("mix-rounds", 0), 1, 3)
	s.swapBlock = reduce(p.prfBuilder("mix-block", 0), 8, 64)
	s.swapP4a = reduce(p.prfBuilder("mix-stride", 0), 2, 13)
	s.swapOff = reduce(p.prfBuilder("mix-offset-base", 0), 0, 15)
	return s
}

// padGated reports whether frame k with payLen gets a non-zero base padding.
//
// b1: gate iff padCount>k OR (payLen<=smallLimit AND payLen%padInterval==0).
// b2: gate iff padCount>k OR (k%padInterval==0) OR payLen<=smallLimit — the
// interval test moved to the frame index k (validated: large frames at
// k%padInterval==0 carry base padding, the rest do not). The exact small-frame
// payLen threshold (a value above smallLimit) and the small-frame write-target
// jitter are the lone open item (anti-fingerprint only).
func (s *v6Shape) padGated(k uint32, payLen int) bool {
	if s.padCount > int(k) {
		return true
	}
	if s.gateByFrame {
		if s.padInterval > 0 && int(k)%s.padInterval == 0 {
			return true
		}
		return payLen <= s.smallLimit
	}
	return payLen <= s.smallLimit && s.padInterval > 0 && payLen%s.padInterval == 0
}

// writeTarget returns the per-frame shaping target frame size.
func (p *V6Profile) writeTarget(s *v6Shape, k uint32, accumulated int) int {
	// Large frames already exceed the largest shaping bucket (1460); the official
	// short-circuits and emits no top-up padding.
	if accumulated > 1459 {
		return accumulated
	}
	pct := accumulated * s.fa / 100
	// Bucket: the first e6 frames use the per-frame write-seq table e8[k]; later
	// frames pick a write-bucket d6[·] indexed by PRF(write-target, k, accumulated).
	var bucket int
	if int(k) < s.e6 && int(k) < len(s.e8) {
		bucket = s.e8[k]
	} else {
		bucket = s.d6[p.shapeStream(domWriteTarget, k, uint32(accumulated))%v6D5]
	}
	// write-mode 2 jitters the bucket by a per-frame signed offset in [-W, +W]
	// (W = writeJitter), clamped to ≥1. (snell-server v6.0.0b2 @0x39ced.)
	if s.writeMode == 2 && s.writeJitter > 0 {
		rem := int(p.shapeStream(domWriteJitter, k, 0) % uint32(2*s.writeJitter+1))
		bucket += rem - s.writeJitter
		if bucket <= 0 {
			bucket = 1
		}
	}
	coin := p.shapeStream(domWriteTarget, k, uint32(pct)) & 1
	target := bucket + pct
	if coin != 0 {
		target = bucket - pct/2
	}
	// Top-up loop: while the frame still doesn't reach target, jump to a larger
	// write-bucket d6[·]; if that bucket isn't larger, bump by padHi (the official
	// @0x39b80 loop — GDB-decoded: `if d6[idx] > target {target=d6[idx]} else
	// {target += padHi}`, capped at 0xffff).
	for i := 0; accumulated > target && i < 300; i++ {
		idx := p.shapeStream(domWriteNext, k, uint32(target)) % v6D5
		if s.d6[idx] > target {
			target = s.d6[idx]
		} else {
			target += s.padHi
			if target > 0xffff {
				break
			}
		}
	}
	return target
}

// padLenFor computes the data-frame padding length for frame k (snell-server
// v6.0.0b2 padLen orchestrator @0x3b040).
//
//	base       = gated ? reduce(PRF(payload-padding,payLen,k), padLo, padHi) : 0
//	overhead   = (R if first frame) + hAADlen + 23 + payLen + 16
//	wt         = write_target(overhead + base)
//	padLen     = (overhead+base < wt) ? base + min(730, wt-(overhead+base)) : base
//
// The padding top-up over the base is clamped to the pad cap (730); only the
// excess up to that cap is added, not the full write_target gap. (GDB-validated:
// for the first frame the region R *is* part of the shaping account.)
func (p *V6Profile) padLenFor(s *v6Shape, k uint32, payLen, hAADlen int, firstFrame bool) int {
	base := 0
	if s.padGated(k, payLen) {
		base = reduce(p.shapeStream(domPayloadPadding, k, uint32(payLen)), s.padLo, s.padHi)
	}
	// overhead = [region if first] + hAAD + sealed header(7+16) + payLen + data tag(16)
	//
	// A zero-chunk frame (payLen == 0) carries no sealed payload, so it has no
	// trailing data tag — only the sealed header. Add the data tag only when a
	// payload is present; this keeps data-frame sizing identical while letting
	// padLenFor model the official server's padded half-close frame.
	overhead := hAADlen + (v4HeaderPlainSize + v6TagSize) + payLen
	if payLen > 0 {
		overhead += v6TagSize
	}
	if firstFrame {
		overhead += p.R
	}
	accumulated := overhead + base
	wt := p.writeTarget(s, k, accumulated)
	if accumulated < wt {
		extra := wt - accumulated
		if extra > v6PadCap {
			extra = v6PadCap
		}
		return base + extra
	}
	return base
}

// padBytes fills b (len = padLen) with the deterministic padding keystream:
// blake2b_keyed(seed, "padding" || be32(padLen) || be32(ctr)) full 32-byte
// blocks for ctr = 0,1,2,… (content is anti-fingerprint only; the receiver
// reads it as GCM AAD off the wire, so any bytes interoperate).
func (p *V6Profile) padBytes(b []byte) {
	n := len(b)
	binPadLen := uint32(n)
	for off, ctr := 0, uint32(0); off < n; ctr++ {
		blk := p.padBlock(binPadLen, ctr)
		off += copy(b[off:], blk[:])
	}
}

// swapData applies (and inverts — it is its own inverse) the v6 padding<->ct
// interleave for the deployment's swap mode, in place. frame is the frame index
// (k), needed by the mode-2 per-round phase.
//
// The swap dispatch (snell-server v6.0.0b2 @0x39787/0x38e80) is: mode 1 → block
// swap; mode 0/2 → periodic single-byte swap with per-round period
// P = swapP4a + (r mod 3). For mode 0 the phase is swapOff mod P; for mode 2 it
// is (PRF₃(round, frame) + swapOff) mod P, where PRF₃ is the domain-3 (mix-
// offset / salt-scatter) base PRF — i.e. mode 2 = mode 0 plus a keyed per-round,
// per-frame phase jitter. (Reverse-engineered + GDB-validated; the lone mode-2
// branch is at @0x3946e → @0x395b0.)
func (s *v6Shape) swapData(padding, ct []byte, frame uint32) {
	lim := len(padding)
	if len(ct) < lim {
		lim = len(ct)
	}
	if lim == 0 {
		return
	}
	if s.swapMode == 1 { // block swap
		bs := s.swapBlock
		if bs <= 0 {
			return
		}
		for r := 0; r < s.swapRounds; r++ {
			for i := (r & 1) * bs; i+bs <= lim; i += 2 * bs {
				for x := 0; x < bs; x++ {
					padding[i+x], ct[i+x] = ct[i+x], padding[i+x]
				}
			}
		}
		return
	}
	// periodic single-byte swap (modes 0 and 2).
	for r := 0; r < s.swapRounds; r++ {
		period := s.swapP4a + (r % 3)
		if period <= 0 {
			period = 1
		}
		phi := s.swapOff % period
		if s.swapMode == 2 && s.swapPhase != nil {
			phi = int((s.swapPhase(uint32(r), frame) + uint32(s.swapOff)) % uint32(period))
		}
		for i := phi; i < lim; i += period {
			padding[i], ct[i] = ct[i], padding[i]
		}
	}
}
