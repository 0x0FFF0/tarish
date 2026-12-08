# Third-party notices

Tarish embeds OpenSnell for Snell v4/v5/v6 TCP.

## OpenSnell

- Project: https://github.com/missuo/opensnell-v6
- Version: v6.0.0
- Revision: 24991712fab716955d542210fa4425ce679f0b16
- License: GPL-3.0-or-later (see `third_party/opensnell/LICENSE.md` and `LICENSE`)
- Local tree: `third_party/opensnell`
- Patch: `third_party/opensnell/PATCH.md`

The nested copy is included through a Go module `replace`. Cryptography and
protocol framing are unchanged. The only maintained patch bounds CONNECT/obfs
first writes with socket deadlines, closes failed and cancelled establishment
paths, and returns connections that are not tied to a short-lived dial context.

Corresponding source for a binary release is this repository, including
`third_party/opensnell`.

## XMRig

Bundled miner binaries remain the existing donate-free XMRig 6.27.0 artifacts
under `bin/`. See upstream https://github.com/xmrig/xmrig.
