/*
 * This file is part of opensnell.
 * SPDX-License-Identifier: GPL-3.0-or-later
 *
 * Snell v6 PSK-derived "protocol profile". Reverse-engineered from the
 * official snell-server v6.0.0b1 and validated bit-exact against it (the
 * derived perm/mask/lengths match the official server's salt extraction for
 * arbitrary PSKs — no probing required). See docs/snell-v6-wire.md.
 *
 * Validated end to end (our client/server <-> official snell-server v6.0.0b1 and
 * a live Surge v6 client, multiple PSKs): profile derivation, salt scatter/gather,
 * AES-128-GCM keying, header frames, and multi-frame streaming in both directions.
 *
 * Two model corrections vs. earlier revisions:
 *   - Header-AAD length for frame k is HeaderAADLen(k) via the *stream* PRF
 *     (salt32 = k, ctr = 0); there is no running byte counter. (The builder PRF
 *     coincides only at k=0, which earlier masked this for single-frame traffic.)
 *   - The data-frame padding<->ciphertext interleave is a *periodic single-byte
 *     swap* (swap pad[i],ct[i] for i ≡ phi mod P), not a 16-byte block swap. The
 *     (P, phi) are profile/length-derived; GCM auth makes them unambiguous, so a
 *     decoder brute-forces the interleave (see unswapV6 in v6.go) rather than
 *     needing the exact rule. Emitters can send padLen=0 (no padding/swap), which
 *     interoperates with the official server and Surge.
 */

package snell

import (
	"encoding/binary"
	"math/bits"

	"golang.org/x/crypto/blake2b"
)

// V6Profile holds the per-deployment parameters derived from the PSK.
//
// The scalar fields and the wire structure (Fisher-Yates salt permutation,
// mask = (j*M)^prf, header-AAD = hLo + prf%hRng) are shared across the v6
// beta variants; only the underlying PRF changed between b1 (keyed-BLAKE2b)
// and b2 (a wyhash/splitmix integer hash, see v6b2_profile.go). The three
// permVal/maskVal/hdrVal closures abstract that PRF so the same Perm()/Mask()/
// HeaderAADLen() and the entire v6 transport (v6.go) serve both variants.
type V6Profile struct {
	seed   []byte
	Rounds int      // mix-rounds, Fisher-Yates round count for the salt permutation
	M      byte     // mix-stride, salt mask multiplier
	R      int      // salt region length on the wire
	hLo    int      // header-AAD length: low bound
	hRng   int      // header-AAD length: range size
	shape  *v6Shape // per-deployment traffic-shaping scalars (see v6_shape.go)

	// PRF closures (set by the variant-specific Derive*). permVal(round, i) is
	// the Fisher-Yates swap PRF; maskVal(j) the salt-mask PRF; hdrVal(k) the
	// per-frame header-AAD PRF (frame index k).
	permVal func(round, i uint32) uint32
	maskVal func(j uint32) uint32
	hdrVal  func(k uint32) uint32

	// Per-frame shaping PRFs (variant-specific, used by v6_shape.go).
	// shapeStream(domain, salt32, ctr) is the stream PRF for write-target /
	// write-next / payload-padding; padBlock(padLen, ctr) is a 32-byte block of
	// the data-frame padding keystream.
	shapeStream func(domain int, salt32, ctr uint32) uint32
	padBlock    func(padLen, ctr uint32) [32]byte

	// frameCap is the per-PSK upper bound on a streamed frame's payload. Only
	// used by the legacy b1 profile path, for which the official chunk-* policy
	// was never reproduced: Drawn deterministically from the PSK into the
	// observed band instead.
	frameCap int

	// Per-frame payload sizing (the official chunk policy, reconstructed from
	// the v6.0.0 binary, see docs/snell-v6-wire.md). ChunkModeled marks that
	// these fields carry the reconstructed policy; writers without it fall back
	// to the in-band approximation via frameSizes.
	ChunkModeled bool
	ChunkMode    uint32 // 0 = linear ramp, 1 = bucket pick, 2 = ramp ± jitter
	ChunkInitial uint16 // ramp reset value (first use / idle)
	ChunkFirst   uint16 // extra clamp applied to frame 0
	ChunkMax     uint16 // per-frame payload cap
	ChunkStep    uint16 // ramp increment per emitted frame
	ChunkJitter  uint16 // mode-2 jitter amplitude
	ChunkBucket  [8]uint16
	IdleReset    uint16 // seconds of inactivity that reset the ramp
}

// v6FrameCapFrom maps a PSK-derived 32-bit value into the observed band of
// official steady-state frame caps, [12288, MaxPayloadLength].
func v6FrameCapFrom(v uint32) int {
	const lo = 12288
	return lo + int(v%uint32(MaxPayloadLength-lo+1))
}

// Shaping PRF domains (indices into the v6 label table).
const (
	domPayloadPadding = 34
	domWriteTarget    = 35
	domWriteJitter    = 36 // write-mode-2 per-frame signed bucket jitter
	domWriteNext      = 37
)

// v6Seed = BLAKE2b-256("snell-shape-v1" || psk), unkeyed.
func v6Seed(psk []byte) []byte {
	h, _ := blake2b.New256(nil)
	h.Write([]byte("snell-shape-v1"))
	h.Write(psk)
	return h.Sum(nil)
}

// prfBuilder ("builder" PRF): msg = label || u32be(0) || u32be(salt32).
// Used for the scalar profile parameters.
func (p *V6Profile) prfBuilder(label string, salt32 uint32) uint32 {
	h, _ := blake2b.New256(p.seed)
	h.Write([]byte(label))
	var b [8]byte
	binary.BigEndian.PutUint32(b[4:], salt32)
	h.Write(b[:])
	o := h.Sum(nil)
	return bits.ReverseBytes32(binary.LittleEndian.Uint32(o[:4]))
}

// prfStream (perm/mask PRF): msg = label || u32be(salt32) || u32be(ctr).
func (p *V6Profile) prfStream(label string, salt32, ctr uint32) uint32 {
	h, _ := blake2b.New256(p.seed)
	h.Write([]byte(label))
	var b [8]byte
	binary.BigEndian.PutUint32(b[0:], salt32)
	binary.BigEndian.PutUint32(b[4:], ctr)
	h.Write(b[:])
	o := h.Sum(nil)
	return bits.ReverseBytes32(binary.LittleEndian.Uint32(o[:4]))
}

func reduce(prf uint32, lo, hi int) int {
	if hi <= lo {
		return lo
	}
	return lo + int(prf%uint32(hi-lo+1))
}

// prefixPair derives a clamped (lo, hi) bound pair. salt32==0x7053 is the
// region pair (lo base 16); salt32==0 is the header-AAD pair (lo base 8).
func (p *V6Profile) prefixPair(salt32 uint32) (int, int) {
	lo := reduce(p.prfBuilder("prefix-min", salt32), 16, 96)
	if salt32 == 0 {
		lo = reduce(p.prfBuilder("prefix-min", 0), 8, 80)
	}
	hi := lo + reduce(p.prfBuilder("prefix-max", salt32), 16, 160)
	if hi > 128 {
		hi = 128
	}
	if lo > hi {
		lo = hi
	}
	return lo, hi
}

// DeriveV6Profile computes the full v6 profile from the PSK.
func DeriveV6Profile(psk []byte) *V6Profile {
	p := &V6Profile{seed: v6Seed(psk)}
	p.Rounds = reduce(p.prfBuilder("mix-rounds", 0x51A7), 1, 4)
	p.M = byte(reduce(p.prfBuilder("mix-stride", 0x51A7), 17, 251))
	lo, hi := p.prefixPair(0x7053)
	p.R = reduce(p.prfBuilder("header-prefix", 0x7053), lo, hi) + 16
	a, b := p.prefixPair(0)
	p.hLo, p.hRng = a, b-a+1
	// b1 PRF closures (keyed-BLAKE2b stream PRF).
	p.permVal = func(round, i uint32) uint32 { return p.prfStream("mix-offset", round+0x51A7, i) }
	p.maskVal = func(j uint32) uint32 { return p.prfStream("padding-motif", 0x51A7, j) }
	p.hdrVal = func(k uint32) uint32 { return p.prfStream("header-prefix", k, 0) }
	p.shapeStream = func(domain int, salt32, ctr uint32) uint32 {
		return p.prfStream(v6b1ShapeLabel(domain), salt32, ctr)
	}
	p.padBlock = p.padKeystreamBlock
	p.shape = p.deriveShape()
	p.frameCap = v6FrameCapFrom(p.prfBuilder("chunk-size", 0))
	return p
}

// v6b1ShapeLabel maps a shaping domain index to its b1 PRF label.
func v6b1ShapeLabel(domain int) string {
	switch domain {
	case domPayloadPadding:
		return "payload-padding"
	case domWriteTarget:
		return "write-target"
	case domWriteNext:
		return "write-next"
	default:
		return ""
	}
}

// Perm is the salt scatter permutation: the first 16 entries of a Fisher-Yates
// shuffle of [0..R-1] over Rounds rounds.
func (p *V6Profile) Perm() []int {
	buf := make([]int, p.R)
	for i := range buf {
		buf[i] = i
	}
	for rnd := 0; rnd < p.Rounds; rnd++ {
		for i := 0; i < p.R; i++ {
			j := i + int(p.permVal(uint32(rnd), uint32(i))%uint32(p.R-i))
			buf[i], buf[j] = buf[j], buf[i]
		}
	}
	out := make([]int, 16)
	copy(out, buf[:16])
	return out
}

// Mask is the 16-byte salt mask: mask[j] = (j*M) XOR (maskVal(j) & 0xff).
func (p *V6Profile) Mask() []byte {
	mk := make([]byte, 16)
	for j := 0; j < 16; j++ {
		mk[j] = byte((uint32(j)*uint32(p.M))^(p.maskVal(uint32(j))&0xff)) & 0xff
	}
	return mk
}

// HeaderAADLen returns the header-frame AAD (padding) length for frame index k
// (0, 1, 2, …). Uses the *stream* PRF with salt32 = k, ctr = 0 — validated
// against the official snell-server v6.0.0b1 across multiple frames: probing a
// live server (PSK akju…, hLo=23 hRng=99) it accepts the request only when
// frame 1's header-AAD length is prfStream(k=1) = 104; the builder PRF gives 117
// and is rejected. The two PRFs coincide only at k=0 (prfStream(0,0) ==
// prfBuilder(0)), which is why single-frame traffic worked under either.
func (p *V6Profile) HeaderAADLen(k uint32) int {
	return p.hLo + int(p.hdrVal(k)%uint32(p.hRng))
}

// ScatterSalt lays a 16-byte salt into the R-byte region: region[perm[j]] =
// salt[j] XOR mask[j]. GatherSalt is the inverse.
func (p *V6Profile) ScatterSalt(region, salt []byte, perm []int, mask []byte) {
	for j := 0; j < 16; j++ {
		region[perm[j]] = salt[j] ^ mask[j]
	}
}
func (p *V6Profile) GatherSalt(region []byte, perm []int, mask []byte) []byte {
	salt := make([]byte, 16)
	for j := 0; j < 16; j++ {
		salt[j] = region[perm[j]] ^ mask[j]
	}
	return salt
}

// SwapDataBlocks applies (and inverts — it is its own inverse) the v6 data-frame
// interleave: even-indexed *full* blocks are exchanged between the padding (GCM
// AAD) and the payloadCipher (pass ct‖tag as `ct`), over the first
// min(len(padding), len(ct)) bytes; a trailing partial block is left in place.
//
// blockSize is 16 for the probed deployment but appears profile-dependent
// (likely the mix-block / chunk parameters) — not yet universally modeled.
func SwapDataBlocks(padding, ct []byte, blockSize int) {
	lim := len(padding)
	if len(ct) < lim {
		lim = len(ct)
	}
	step := 2 * blockSize
	for i := 0; i+blockSize <= lim; i += step {
		for x := 0; x < blockSize; x++ {
			padding[i+x], ct[i+x] = ct[i+x], padding[i+x]
		}
	}
}
