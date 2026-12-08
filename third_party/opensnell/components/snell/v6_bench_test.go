/*
 * This file is part of opensnell.
 * SPDX-License-Identifier: GPL-3.0-or-later
 *
 * Hot-path benchmarks for the v6 frame writer/reader. Steady state must stay
 * allocation-free: the frame is built in one reused per-conn buffer and the
 * AEAD seals/opens in place. Run: go test -run x -bench V6 -benchmem
 */

package snell

import (
	"bytes"
	"testing"
)

type discardSink struct{}

func (discardSink) Write(p []byte) (int, error) { return len(p), nil }

func BenchmarkV6WriteSteady(b *testing.B) {
	prof := DeriveV6b2Profile([]byte("interop-psk-base-01"))
	aead, _ := aesGCM(snellKDF([]byte("interop-psk-base-01"), make([]byte, 16), 16))
	w := &v6Writer{dst: discardSink{}, aead: aead, prof: prof, region: make([]byte, prof.R)}
	w.saltSent = true
	payload := make([]byte, MaxPayloadLength)
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := w.writeFrame(payload); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkV6ReadSteady(b *testing.B) {
	const nFrames = 256
	prof := DeriveV6b2Profile([]byte("interop-psk-base-01"))
	aead, _ := aesGCM(snellKDF([]byte("interop-psk-base-01"), make([]byte, 16), 16))
	var buf bytes.Buffer
	w := &v6Writer{dst: &buf, aead: aead, prof: prof, region: make([]byte, prof.R)}
	w.saltSent = true
	payload := make([]byte, MaxPayloadLength)
	for i := 0; i < nFrames; i++ {
		if err := w.writeFrame(payload); err != nil {
			b.Fatal(err)
		}
	}
	encoded := buf.Bytes()
	out := make([]byte, 32*1024)
	b.SetBytes(int64(len(payload) * nFrames))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		// Fresh reader over the same pre-encoded stream: buffers grow once on the
		// first frame and are reused for the other 255 (amortized ~zero/frame).
		r := &v6Reader{src: bytes.NewReader(encoded), aead: aead, prof: prof}
		for {
			_, err := r.Read(out)
			if err != nil {
				break
			}
		}
	}
}
