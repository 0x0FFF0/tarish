package snell

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// TestProbeChunkParams dumps the reconstructed chunk-policy parameters for
// PSKs given via PROBE_PSKS (comma-separated). Used to pick test PSKs covering
// all chunk modes; guarded so it never runs in CI.
func TestProbeChunkParams(t *testing.T) {
	psks := os.Getenv("PROBE_PSKS")
	if psks == "" {
		t.Skip("no PROBE_PSKS")
	}
	for _, psk := range strings.Split(psks, ",") {
		p := DeriveV6b2Profile([]byte(psk))
		sh := p.shape
		fmt.Printf("psk=%s chunkMode=%d initial=%d first=%d max=%d step=%d jitter=%d idle=%d bucket=%v R=%d swapMode=%d writeMode=%d padLo=%d padHi=%d padCount=%d padInterval=%d smallLimit=%d\n",
			psk, p.ChunkMode, p.ChunkInitial, p.ChunkFirst, p.ChunkMax, p.ChunkStep, p.ChunkJitter, p.IdleReset, p.ChunkBucket, p.R, sh.swapMode, sh.writeMode, sh.padLo, sh.padHi, sh.padCount, sh.padInterval, sh.smallLimit)
	}
}
