/*
 * This file is part of opensnell.
 * SPDX-License-Identifier: GPL-3.0-or-later
 */

package snell

import (
	"bytes"
	"errors"
	"net"
	"testing"
)

// TestV6ChunkGoldenOfficial replays write sequences whose per-frame payLen was
// captured live from the official snell-server v6.0.0 (linux-amd64, loopback,
// one upstream send per write, 0.2–0.3 s apart). The first write is the
// status byte merged with the HTTP header; a 0 write is a zero chunk (session
// end on a reuse connection). These pin the chunk ramp, including the extra
// step after a write the server splits into two or more frames and the step
// the zero chunk itself takes.
func TestV6ChunkGoldenOfficial(t *testing.T) {
	cases := []struct {
		name   string
		psk    string
		writes []int
		want   []int
	}{
		{ // mode 0: single-frame writes do not take the extra step
			"mode0-single-frames", "a196c8ea65c3054f941ebbec",
			[]int{62, 1000, 1000, 20000, 1000, 20000},
			[]int{62, 1000, 1000, 5929, 7487, 6584, 1000, 12141, 7859},
		},
		{ // mode 0: a multi-frame write ending exactly on a cap still steps
			"mode0-exact-boundary", "a196c8ea65c3054f941ebbec",
			[]int{62, 13113, 1000, 20000},
			[]int{62, 2813, 4371, 5929, 1000, 10603, 9397},
		},
		{ // reuse: three sessions on one connection, a zero chunk after each
			"mode0-reuse-zero-chunk", "a196c8ea65c3054f941ebbec",
			[]int{62, 12000, 0, 62, 12000, 0, 62, 12000},
			[]int{62, 2813, 4371, 4816, 62, 12000, 62, 12000},
		},
		{ // mode 2: ramp ± jitter
			"mode2-bursts", "a96bd65f60e01ce46b92adfa",
			[]int{63, 20000, 20000, 20000, 20000, 20000, 20000, 20000, 20000, 20000, 20000, 20000, 20000},
			[]int{63, 2405, 3517, 4561, 5631, 3886, 8826, 10062, 1112, 13100, 6900, 13100, 6900, 13100,
				6900, 13024, 6976, 13100, 6900, 13057, 6943, 13065, 6935, 13100, 6900, 13100, 6900, 13031, 6969},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			psk := []byte(tc.psk)
			prof := DeriveV6b2Profile(psk)
			perm, mask := prof.Perm(), prof.Mask()
			c1, c2 := net.Pipe()
			defer c1.Close()
			defer c2.Close()
			w := newV6Conn(c1, psk, prof, perm, mask)
			r := newV6Conn(c2, psk, prof, perm, mask)

			total := 0
			for _, n := range tc.writes {
				total += n
			}
			errc := make(chan error, 1)
			go func() {
				for _, n := range tc.writes {
					if _, err := w.Write(bytes.Repeat([]byte{'x'}, n)); err != nil && n > 0 {
						errc <- err
						return
					}
				}
				errc <- nil
			}()

			// One Read returns at most one frame's payload when the buffer
			// holds a whole frame.
			buf := make([]byte, 64*1024)
			var got []int
			for read := 0; read < total; {
				n, err := r.Read(buf)
				if errors.Is(err, ErrZeroChunk) {
					continue
				}
				if err != nil {
					t.Fatalf("read: %v", err)
				}
				got = append(got, n)
				read += n
			}
			if err := <-errc; err != nil {
				t.Fatalf("write: %v", err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("frames = %v\nwant     %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("frame %d: payLen %d, official %d\ngot  %v\nwant %v", i, got[i], tc.want[i], got, tc.want)
				}
			}
		})
	}
}
