/*
 * This file is part of opensnell.
 * SPDX-License-Identifier: GPL-3.0-or-later
 *
 * Snell v6.0.0b2 encoder traffic-shaping. Same structure as b1 (v6_shape.go):
 * per-frame padding length, write-target sizing, and the padding<->ciphertext
 * swap — only the PRF changed (keyed-BLAKE2b -> the b2 integer hash). The slot
 * mapping is the consistent b1->b2 stream mapping: prfBuilder(label, X) ->
 * prf(domain, a=X, b=0); prfStream(label, salt32, ctr) -> prf(domain, a=ctr,
 * b=salt32). All bounds/labels are identical to b1.
 */

package snell

import "encoding/binary"

// Shaping label domains (label-table indices).
const (
	domPadMin        = 7
	domPadMax        = 8
	domPadCount      = 9
	domPadInterval   = 10
	domSmallLimit    = 11
	domMixMode       = 16
	domMixRounds     = 17
	domMixStride     = 18
	domMixOffsetBase = 19
	domMixBlock      = 20
	domWritePolicy   = 28
	domWriteFirst    = 29
	domWriteBucket   = 30
	domWriteSeq      = 31
	domWriteJittersz = 32 // write-mode-2 jitter range W = reduce(PRF(32), 8, 96)
	domPadding       = 0
)

// deriveV6b2Shape computes the b2 shaping scalars from the seed (same bounds and
// labels as b1's deriveShape, via the b2 PRF). b(d, X) is the builder PRF.
func deriveV6b2Shape(k [4]uint64) *v6Shape {
	b := func(d int, x uint32) uint32 { return v6b2Prf(k, uint32(d), x, 0) }
	s := &v6Shape{}
	s.padLo = reduce(b(domPadMin, 0), 24, 160)
	s.padHi = s.padLo + reduce(b(domPadMax, 0), 160, 960)
	if s.padHi > v6PadCap {
		s.padHi = v6PadCap
	}
	if s.padLo > s.padHi {
		s.padLo = s.padHi
	}
	s.padCount = reduce(b(domPadCount, 0), 2, 8)
	s.padInterval = reduce(b(domPadInterval, 0), 2, 11)
	s.smallLimit = reduce(b(domSmallLimit, 0), 96, 768)
	s.e6 = reduce(b(domWriteFirst, 0), 4, 8)
	s.fa = reduce(b(domWritePolicy, 0x504C), 8, 48)
	// Write-target bucket policy: writeMode = PRF(write-policy) mod 3; mode 2 adds
	// a per-frame signed bucket jitter of magnitude W = reduce(PRF(32), 8, 96).
	s.writeMode = int(b(domWritePolicy, 0) % 3)
	s.writeJitter = reduce(b(domWriteJittersz, 0), 8, 96)
	for i := 0; i < v6D5; i++ {
		s.e8[i] = reduce(b(domWriteSeq, uint32(i)), 360, 1460)
		s.d6[i] = reduce(b(domWriteBucket, uint32(i)), 320, 1460)
	}
	s.swapMode = int(b(domMixMode, 0) % 3)
	s.swapRounds = reduce(b(domMixRounds, 0), 1, 3)
	s.swapBlock = reduce(b(domMixBlock, 0), 8, 64)
	s.swapP4a = reduce(b(domMixStride, 0), 2, 13)
	s.swapOff = reduce(b(domMixOffsetBase, 0), 0, 15)
	// Mode-2 per-round phase: phi = (PRF(round, frame) + swapOff) mod P. The PRF
	// is the standard domain-3 scalar PRF v6b2Prf(3, round, frame) — domain 3
	// routes to family 16, so the base is base_field(16) (NOT the direct
	// base_field(3) used by the salt scatter; the swap goes through the routed
	// cache @0x38c30). GDB-validated against the live server (psk base-06: r0/1/2
	// PRF = 548644951/1737043106/1267027012). (snell-server v6.0.0b2 swap @0x395b0.)
	base16 := v6b2BaseField(v6b2Route[3], k) // route[3] == 16
	s.swapPhase = func(round, frame uint32) uint32 { return v6b2PrfBase(base16, 3, round, frame) }
	s.gateByFrame = true // b2 gates base padding on the frame index (k%padInterval)
	return s
}

// v6b2PadBlock returns a 32-byte block of the b2 data-frame padding keystream
// for (padLen, ctr). The content is read by the receiver as GCM AAD off the wire
// (any bytes interoperate); this fills it with a deterministic b2-PRF keystream.
func v6b2PadBlock(k [4]uint64, padLen, ctr uint32) [32]byte {
	var out [32]byte
	for j := uint32(0); j < 8; j++ {
		binary.BigEndian.PutUint32(out[j*4:], v6b2Prf(k, domPadding, padLen, ctr*8+j))
	}
	return out
}
