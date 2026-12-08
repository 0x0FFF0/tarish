/*
 * This file is part of opensnell.
 * SPDX-License-Identifier: GPL-3.0-or-later
 *
 * Snell v6.0.0**b2** PSK-derived profile. Reverse-engineered from the official
 * snell-server v6.0.0b2 and validated bit-exact against the live binary (GDB:
 * two PSKs, all parameter families, plus the salt scatter end-to-end). See
 * docs/snell-v6b2-derivation.md.
 *
 * b2 keeps the *entire* wire structure of b1 (Fisher-Yates salt permutation,
 * mask = (j*M)^prf, header-AAD = hLo + prf%hRng, the v4/v5 inner protocol, and
 * the Argon2id+AES-128-GCM crypto) but replaces the per-parameter PRF: b1 used
 * keyed-BLAKE2b; b2 uses a fast non-cryptographic integer hash (wyhash-style
 * seed mix + splitmix64). The recipe — same domains, same salt seeds
 * 0x51A7/0x7053, same reduce bounds — is unchanged, so for a given PSK only the
 * derived values differ. Hence b2 is NOT wire-compatible with b1; it gets its
 * own profile here. This is also a core part of b2's performance fix (it removes
 * b1's per-frame BLAKE2b cost center).
 */

package snell

import (
	"encoding/binary"
	"math/bits"

	"golang.org/x/crypto/blake2b"
)

// v6b2Const24 is the opaque 24-byte domain-separation constant prepended to the
// PSK for the seed: seed = BLAKE2b-256(v6b2Const24 || psk).
var v6b2Const24 = []byte{
	0x8d, 0x41, 0xa7, 0x13, 0x5c, 0xe2, 0x09, 0xbb,
	0x70, 0x2f, 0xd6, 0x94, 0x33, 0x18, 0xc0, 0x6e,
	0x4a, 0x91, 0x25, 0xfd, 0xb8, 0x03, 0x77, 0xac,
}

// v6b2FamConst maps a base-field domain to its baked-in 64-bit constant (the
// seven movabs constants in the official setup routine). Scalar parameters fetch
// their base via the family route below; the salt scatter (perm + mask) keys
// directly off base_field(domain 3).
var v6b2FamConst = map[int]uint64{
	16: 0xc9f4260b7d1e835a, // mix
	5:  0xb46c2e7d9a1538f1, // pad/misc
	0:  0x5d9217c083e64ab9, // length/prefix
	21: 0x62d0b5e19c4a783f, // chunk
	28: 0x917b3c48e6a205d4, // write
	2:  0xa71f0c54d8396e2b, // padding-motif
	3:  0x3e8a91b52740f6cd, // mix-offset (salt scatter)
}

// v6b2Route maps each parameter domain (0..39) to its family base-field domain
// (recovered from the @0x38c30 jump table, rebased +0x60).
var v6b2Route = buildV6b2Route()

func buildV6b2Route() map[int]int {
	r := make(map[int]int, 40)
	for _, d := range []int{3, 16, 17, 18, 19, 20} {
		r[d] = 16
	}
	for _, d := range []int{4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 27} {
		r[d] = 5
	}
	for _, d := range []int{0, 1, 14, 15, 33, 34} {
		r[d] = 0
	}
	for _, d := range []int{21, 22, 23, 24, 25, 26, 38, 39} {
		r[d] = 21
	}
	for _, d := range []int{28, 29, 30, 31, 32, 35, 36, 37} {
		r[d] = 28
	}
	r[2] = 2
	return r
}

// v6b2Seed returns the 4 little-endian u64 words of BLAKE2b-256(const24 || psk).
func v6b2Seed(psk []byte) [4]uint64 {
	h, _ := blake2b.New256(nil)
	h.Write(v6b2Const24)
	h.Write(psk)
	d := h.Sum(nil)
	var k [4]uint64
	for i := 0; i < 4; i++ {
		k[i] = binary.LittleEndian.Uint64(d[i*8:])
	}
	return k
}

// splitmix64 is the standard SplitMix64 finalizer (binary @0x38b70).
func splitmix64(z uint64) uint64 {
	z ^= z >> 30
	z *= 0xbf58476d1ce4e5b9
	z ^= z >> 27
	z *= 0x94d049bb133111eb
	z ^= z >> 31
	return z
}

// v6b2BaseField computes a family base field from the seed (binary @0x38bb0).
func v6b2BaseField(fd int, k [4]uint64) uint64 {
	cf := v6b2FamConst[fd]
	x := (uint64(fd) * 0xd6e8feb86659fd93) ^
		(cf + 0xa0761d6478bd642f) ^
		k[0] ^
		(k[1] + 0x9e3779b97f4a7c15) ^
		bits.RotateLeft64(k[2], 17) ^
		bits.RotateLeft64(k[3], -11)
	return splitmix64(x)
}

// v6b2PrfBase is the core PRF given an explicit base field (binary @0x38c90).
// a feeds the 0x589965cc.. slot, b the 0xe7037ed1.. slot.
func v6b2PrfBase(base uint64, d, a, b uint32) uint32 {
	h := base ^
		(uint64(a)*0x589965cc75374cc3 + 0x33a213ec50ffe2e9) ^
		(uint64(d) * 0x9e3779b97f4a7c15) ^
		(uint64(b)*0xe7037ed1a0b428db + 0x8f3907f7b2b80c35)
	h = splitmix64(h)
	return uint32(h ^ (h >> 32))
}

// v6b2Prf is the scalar-parameter PRF: base via the family jump-table route.
func v6b2Prf(k [4]uint64, d, a, b uint32) uint32 {
	return v6b2PrfBase(v6b2BaseField(v6b2Route[int(d)], k), d, a, b)
}

// DeriveV6b2Profile computes the full v6 **b2** profile from the PSK. Validated
// bit-exact against snell-server v6.0.0b2 (e.g. PSK "0123456789abcdef" ->
// rounds=1, M=237, R=111, hLo=43, hRng=19, perm/mask match the live server).
func DeriveV6b2Profile(psk []byte) *V6Profile {
	k := v6b2Seed(psk)
	prf := func(d, a, b uint32) uint32 { return v6b2Prf(k, d, a, b) }

	p := &V6Profile{}
	p.Rounds = reduce(prf(17, 0x51A7, 0), 1, 4)
	p.M = byte(reduce(prf(18, 0x51A7, 0), 17, 251))

	rlo := reduce(prf(14, 0x7053, 0), 16, 96)
	rhi := rlo + reduce(prf(15, 0x7053, 0), 16, 160)
	if rhi > 128 {
		rhi = 128
	}
	if rlo > rhi {
		rlo = rhi
	}
	p.R = reduce(prf(33, 0x7053, 0), rlo, rhi) + 16

	hlo := reduce(prf(14, 0, 0), 8, 80)
	hhi := hlo + reduce(prf(15, 0, 0), 16, 160)
	if hhi > 128 {
		hhi = 128
	}
	if hlo > hhi {
		hlo = hhi
	}
	p.hLo, p.hRng = hlo, hhi-hlo+1

	// Salt scatter (perm + mask) keys off base_field(domain 3); perm uses the
	// domain-3 term, mask the domain-2 term. The slot mapping matches the live
	// binary (perm: a=i, b=round+0x51A7; mask: a=j, b=0x51A7).
	b3 := v6b2BaseField(3, k)
	p.permVal = func(round, i uint32) uint32 { return v6b2PrfBase(b3, 3, i, round+0x51A7) }
	p.maskVal = func(j uint32) uint32 { return v6b2PrfBase(b3, 2, j, 0x51A7) }
	// Per-frame header-AAD: the frame index goes in the b slot (validated against
	// the live server: H(0)=prf(33,0,0), H(1)=prf(33,0,1), ...). This matches the
	// b1->b2 stream mapping prfStream(salt32, ctr) -> prf(a=ctr, b=salt32) with
	// salt32 = frame index, ctr = 0.
	p.hdrVal = func(frame uint32) uint32 { return prf(33, 0, frame) }

	// Per-frame shaping (padLen / write-target / padding keystream + swap), the
	// b2 port of v6_shape.go. shapeStream(domain, salt32, ctr) -> prf(a=ctr,
	// b=salt32). Emitting the official padLen+swap makes opensnell's b2 traffic
	// byte-indistinguishable from the official server.
	p.shapeStream = func(domain int, salt32, ctr uint32) uint32 {
		return v6b2Prf(k, uint32(domain), ctr, salt32)
	}
	p.padBlock = func(padLen, ctr uint32) [32]byte { return v6b2PadBlock(k, padLen, ctr) }
	p.shape = deriveV6b2Shape(k)
	p.frameCap = v6FrameCapFrom(prf(38, 0, 0))
	deriveV6b2Chunk(p, prf)
	return p
}

// deriveV6b2Chunk reconstructs the official per-frame payload sizing (the
// chunk-* family) from the PSK. Recovered from the v6.0.0 binary by Ghidra
// decompilation of the write pipeline; values follow the decoder, including its
// clamps. Domains 21–26 and 38/39 all route to the chunk family.
func deriveV6b2Chunk(p *V6Profile, prf func(d, a, b uint32) uint32) {
	initial := reduce(prf(22, 0, 0), 0x200, 0x5b4) // [512, 1460]
	if initial < 96 {
		initial = 96
	}
	if initial > 1460 {
		initial = 1460
	}
	cmax := reduce(prf(23, 0, 0), 0x2000, 0x3fff) // [8192, 16383]
	step := reduce(prf(24, 0, 0), 0x400, 0x1000)  // [1024, 4096]
	if step > 0xb68 {                             // 2920
		step = 0xb68
	}
	if step > cmax {
		step = cmax
	}
	jitter := reduce(prf(25, 0, 0), 0x10, 0xc0) // [16, 192]
	if jitter > 0xb6 {                          // 182
		jitter = 0xb6
	}
	var bucket [8]uint16
	for i := 0; i < 8; i++ {
		e := reduce(prf(26, uint32(i), 0), 0x1000, cmax)
		if e < 0x1000 {
			e = 0x1000
		}
		if e > cmax {
			e = cmax
		}
		bucket[i] = uint16(e)
	}
	first := reduce(prf(22, 0xf17c, 0), 0x100, 0x300) // [256, 768]
	if first > initial {
		first = initial
	}
	if first < 0x100 {
		first = 0x100
	}
	idle := reduce(prf(27, 0, 0), 12, 90)

	p.ChunkModeled = true
	p.ChunkMode = prf(21, 0, 0) % 3
	p.ChunkInitial = uint16(initial)
	p.ChunkFirst = uint16(first)
	p.ChunkMax = uint16(cmax)
	p.ChunkStep = uint16(step)
	p.ChunkJitter = uint16(jitter)
	p.ChunkBucket = bucket
	p.IdleReset = uint16(idle)
}
