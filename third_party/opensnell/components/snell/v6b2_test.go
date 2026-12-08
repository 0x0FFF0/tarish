/*
 * This file is part of opensnell.
 * SPDX-License-Identifier: GPL-3.0-or-later
 */

package snell

import (
	"encoding/hex"
	"testing"
)

// Golden values captured from the live snell-server v6.0.0b2 binary via GDB
// (see docs/snell-v6b2-derivation.md). The scalars and the salt scatter
// (perm/mask) were validated end-to-end against the running server.
func TestV6b2ProfileGolden(t *testing.T) {
	p := DeriveV6b2Profile([]byte("0123456789abcdef"))

	if p.Rounds != 1 || p.M != 237 || p.R != 111 || p.hLo != 43 || p.hRng != 19 {
		t.Fatalf("scalars = rounds=%d M=%d R=%d hLo=%d hRng=%d; want 1/237/111/43/19",
			p.Rounds, p.M, p.R, p.hLo, p.hRng)
	}

	wantPerm := []int{80, 54, 53, 81, 86, 110, 44, 15, 105, 65, 109, 40, 24, 75, 16, 97}
	perm := p.Perm()
	if len(perm) != len(wantPerm) {
		t.Fatalf("perm len = %d; want %d", len(perm), len(wantPerm))
	}
	for i := range wantPerm {
		if perm[i] != wantPerm[i] {
			t.Fatalf("perm = %v; want %v", perm, wantPerm)
		}
	}

	const wantMask = "9bcc46aaf7b9c9df525089892199d1d0"
	if got := hex.EncodeToString(p.Mask()); got != wantMask {
		t.Fatalf("mask = %s; want %s", got, wantMask)
	}

	// Per-frame header-AAD: H(k) = hLo + prf(33,0,k)%hRng (frame index in the b
	// slot). Validated against the live b2 server's multi-frame read path.
	for k, want := range []int{44, 45, 47, 49} {
		if got := p.HeaderAADLen(uint32(k)); got != want {
			t.Fatalf("HeaderAADLen(%d) = %d; want %d", k, got, want)
		}
	}

	// b1 must derive different values for the same PSK (wire-incompatible).
	if b1 := DeriveV6Profile([]byte("0123456789abcdef")); b1.M == p.M && b1.R == p.R {
		t.Fatalf("b2 profile unexpectedly equals b1 (M=%d R=%d)", p.M, p.R)
	}
}

// Second independent PSK, validated against the live binary (rounds=4, M=247).
func TestV6b2ProfileSecondPSK(t *testing.T) {
	p := DeriveV6b2Profile([]byte("snell-v6-test-key-2"))
	if p.Rounds != 4 || p.M != 247 {
		t.Fatalf("rounds=%d M=%d; want 4/247", p.Rounds, p.M)
	}
}

// Write-target golden values captured from the live b2 server via GDB at the
// writeTarget function (@0x39b90): (frame k, accumulated) -> write_target. These
// exercise mode-A (write-policy != 2) and the jitter top-up. See
// docs/snell-v6b2-derivation.md.
func TestV6b2WriteTargetModeA(t *testing.T) {
	p := DeriveV6b2Profile([]byte("interop-psk-base-01"))
	s := p.shape
	if s.writeMode != 0 {
		t.Fatalf("writeMode = %d; want 0 (mode A)", s.writeMode)
	}
	cases := []struct{ k, acc, want int }{
		{0, 856, 1147}, {0, 878, 1563}, {0, 848, 1554}, {0, 777, 1159},
		{0, 972, 1128}, {0, 1415, 1943}, {0, 1727, 1727}, {1, 998, 1288},
	}
	for _, c := range cases {
		if got := p.writeTarget(s, uint32(c.k), c.acc); got != c.want {
			t.Fatalf("writeTarget(k=%d, acc=%d) = %d; want %d", c.k, c.acc, got, c.want)
		}
	}
}

// Write-target mode B (write-policy == 2): the bucket is jittered by a per-frame
// signed offset in [-W, +W]. Golden tuples captured from the live server.
func TestV6b2WriteTargetModeB(t *testing.T) {
	p := DeriveV6b2Profile([]byte("interop-psk-base-08"))
	s := p.shape
	if s.writeMode != 2 || s.writeJitter != 9 {
		t.Fatalf("writeMode=%d writeJitter=%d; want 2/9", s.writeMode, s.writeJitter)
	}
	cases := []struct{ k, acc, want int }{
		{0, 1263, 1923}, {0, 480, 1325}, {0, 531, 1331}, {0, 735, 1224},
		{0, 950, 1211}, {1, 1005, 1545}, {1, 470, 1481}, {2, 865, 1465},
	}
	for _, c := range cases {
		if got := p.writeTarget(s, uint32(c.k), c.acc); got != c.want {
			t.Fatalf("writeTarget(k=%d, acc=%d) = %d; want %d", c.k, c.acc, got, c.want)
		}
	}
}

// Mode-2 swap per-round phase PRF: phi = (PRF₃(round, frame) + swapOff) mod P,
// PRF₃ = v6b2PrfBase(base_field(16), 3, round, frame). Golden PRF values
// captured from the live server (psk base-06, frame 0, rounds 0/1/2).
func TestV6b2SwapMode2Phase(t *testing.T) {
	p := DeriveV6b2Profile([]byte("interop-psk-base-06"))
	if p.shape.swapMode != 2 {
		t.Fatalf("swapMode = %d; want 2", p.shape.swapMode)
	}
	want := []uint32{548644951, 1737043106, 1267027012}
	for r, w := range want {
		if got := p.shape.swapPhase(uint32(r), 0); got != w {
			t.Fatalf("swapPhase(round=%d, frame=0) = %d; want %d", r, got, w)
		}
	}
}

// The salt scatter/gather must round-trip: a salt laid into a region by the
// client must be recovered by the server's gather (same perm/mask).
func TestV6b2SaltRoundTrip(t *testing.T) {
	p := DeriveV6b2Profile([]byte("0123456789abcdef"))
	perm, mask := p.Perm(), p.Mask()
	salt := make([]byte, 16)
	for i := range salt {
		salt[i] = byte(i*7 + 3)
	}
	region := make([]byte, p.R) // zero fill stands in for motif padding
	p.ScatterSalt(region, salt, perm, mask)
	got := p.GatherSalt(region, perm, mask)
	if hex.EncodeToString(got) != hex.EncodeToString(salt) {
		t.Fatalf("salt round-trip failed: got %x want %x", got, salt)
	}
}
