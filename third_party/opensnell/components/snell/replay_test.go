package snell

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
)

// TestReplayCapture replays a V6RX capture (lines: "V6RX k=%d payLen=%d padLen=%d ...")
// against the reconstructed chunk policy, frame for frame. CAPTURE=path,
// PROBE_PSKS=psk. Under a saturated bulk download the official server's
// payLen IS its chunk cap, so exact per-frame equality is the 1:1 check.
func TestReplayCapture(t *testing.T) {
	path := os.Getenv("CAPTURE")
	psk := os.Getenv("PROBE_PSKS")
	if path == "" || psk == "" {
		t.Skip("need CAPTURE + PROBE_PSKS")
	}
	p := DeriveV6b2Profile([]byte(psk))
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	type frame struct{ k, payLen, padLen int }
	var frames []frame
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		ln := sc.Text()
		if !strings.HasPrefix(ln, "V6RX k=") {
			continue
		}
		getInt := func(key string) int {
			i := strings.Index(ln, key+"=")
			if i < 0 {
				return -1
			}
			rest := ln[i+len(key)+1:]
			j := strings.IndexAny(rest, " \t")
			if j < 0 {
				j = len(rest)
			}
			v, _ := strconv.Atoi(rest[:j])
			return v
		}
		frames = append(frames, frame{getInt("k"), getInt("payLen"), getInt("padLen")})
	}
	if len(frames) == 0 {
		t.Fatal("no frames parsed")
	}

	modelCap := func(k uint32, ramp uint32) int {
		cur := int(ramp)
		if cur <= 0 {
			cur = int(p.ChunkInitial)
		}
		cap := cur
		switch p.ChunkMode {
		case 1:
			idx := int(p.shapeStream(38, k, uint32(cur)) % 8)
			cap = int(p.ChunkBucket[idx])
		case 2:
			js := int(p.ChunkJitter)
			d := int(p.shapeStream(39, k, uint32(cur))%uint32(2*js+1)) - js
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
		return cap
	}

	ramp := uint32(p.ChunkInitial)
	advance := func() {
		ramp += uint32(p.ChunkStep)
		if ramp > uint32(p.ChunkMax) {
			ramp = uint32(p.ChunkMax)
		}
	}
	// A short frame ends a write batch; a batch of two or more frames
	// advances the ramp one extra step (see v6Writer.Write). Under bulk load
	// a batch that ends exactly on a cap boundary is invisible here, which
	// can only show up as lag, never as over.
	batchFrames := 0
	exact, lag, over := 0, 0, 0
	var mism []string
	for _, fr := range frames {
		cap := modelCap(uint32(fr.k), ramp)
		// frame-0 clamp
		if fr.k == 0 && cap > int(p.ChunkFirst) {
			cap = int(p.ChunkFirst)
		}
		if fr.payLen == 0 {
			continue // half-close frame; cap not consumed
		}
		switch {
		case fr.payLen == cap:
			exact++
		case fr.payLen < cap:
			lag++
			if len(mism) < 10 {
				mism = append(mism, fmt.Sprintf("k=%d payLen=%d cap=%d (short %d)", fr.k, fr.payLen, cap, cap-fr.payLen))
			}
		default:
			over++
			if len(mism) < 10 {
				mism = append(mism, fmt.Sprintf("k=%d payLen=%d cap=%d (OVER)", fr.k, fr.payLen, cap))
			}
		}
		advance()
		batchFrames++
		if fr.payLen < cap {
			if batchFrames >= 2 {
				advance()
			}
			batchFrames = 0
		}
	}
	for _, m := range mism {
		t.Log(m)
	}
	t.Logf("frames=%d exact=%d lag=%d over=%d (mode=%d max=%d step=%d initial=%d jitter=%d first=%d)",
		len(frames), exact, lag, over, p.ChunkMode, p.ChunkMax, p.ChunkStep, p.ChunkInitial, p.ChunkJitter, p.ChunkFirst)
}
