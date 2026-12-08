# OpenSnell

English | [简体中文](README_zh.md)

A Go implementation of the Snell proxy protocol, versions **4**, **5**, and
**6** — server-side and client-side, with **end-to-end interoperability against
the official Surge `snell-server`** (v5.0.1, the v6.0.0 b1/b2/b3/b4 betas, the
rc/rc2 release candidates and the final v6.0.0) verified for every code path below.

The current focus is **Snell v6.0.0** (final; the rc2 binary promoted unchanged)
— wire-identical to b2/b3/b4. b3 added
the `mode` setting (`default` / `unshaped` / `unsafe-raw`), rc fixed a
first-few-packets UDP-forwarding truncation, and rc2 returns a clear error when a
client targets an IP family disabled by `dns-ip-preference`. v6.0.0 also accepts
several comma-separated `listen` addresses and requires a 12–255-byte PSK. See
**[Protocol versions](#protocol-versions)** for how v4/v5 and the v6 releases differ
and which one to pick.

Snell v5's UDP/QUIC proxy mode is supported on the **server** only; pair it
with the **Surge** client (or any other v5-capable client) when you need
HTTP/3 acceleration for downstream applications.

> **Looking for features the official Surge `snell-server` does not have?**
> The [`alpha`](https://github.com/missuo/opensnell/tree/alpha) branch tracks
> `main` and layers experimental, non-Surge-standard extensions on top —
> currently `tcp-brutal` congestion control. `main` stays interop-pure with
> the official server; `alpha` is where we add features Surge doesn't ship.

### Why no v1 / v2 / v3?

This project deliberately drops support for the older Snell protocols.
Their stream framing predates the v4 padding/AEAD redesign and is at this
point trivially fingerprintable on the wire — in particular, traffic
patterns of v1/v2/v3 no longer reliably traverse the GFW and they
generally are not recommended for new deployments. If you have a legacy
v1/v2 setup you cannot retire yet, the sibling project
[open-snell](https://github.com/icpz/open-snell) (and its forks) still
implements those versions; this codebase focuses on the v4 / v5 / v6 wire
that the current Surge `snell-server` speaks.

## Feature matrix

v4/v5 and v6 differ enough on the control surface to warrant separate tables —
most notably **v6 drops the `http`/`tls` obfs layer** (its built-in shaping
replaces it) **and the v5 QUIC proxy mode**, while adding the `mode` selector.

### Snell v4 / v5

| Path                                  | `snell-server` | `snell-client` |
| ------------------------------------- | -------------- | -------------- |
| TCP CONNECT                           | ✅             | ✅             |
| TCP CONNECT with reuse (`CommandConnectV2`) | ✅       | ✅             |
| UDP-over-TCP (snell datagram)         | ✅             | ✅             |
| `http` / `tls` obfs                   | ✅             | ✅             |
| Dynamic Record Sizing (v5)            | ✅             | ✅             |
| `egress-interface`                    | ✅             | —              |
| `ipv6` outbound family toggle         | ✅             | —              |
| Custom upstream DNS (`dns = …`)       | ✅             | —              |
| TCP Fast Open (Linux only)            | ✅             | ✅             |
| **QUIC proxy mode**                   | ✅             | use Surge      |

### Snell v6 (b1 / b2 / b3 / b4 / rc / rc2 / v6.0.0)

| Path                                  | `snell-server` | `snell-client` |
| ------------------------------------- | -------------- | -------------- |
| TCP CONNECT                           | ✅             | ✅             |
| TCP CONNECT with reuse (`CommandConnectV2`) | ✅       | ✅             |
| UDP-over-TCP (snell datagram)         | ✅             | ✅             |
| **`mode`** (default / unshaped / unsafe-raw, b3) | ✅  | ✅             |
| Always runs the latest v6 release (v6.0.0) | ✅        | ✅             |
| Multi-address `listen` (v6.0.0)       | ✅             | —              |
| Built-in per-frame shaping (default mode) | ✅          | ✅             |
| `dns-ip-preference` incl. `ipv4-only`/`ipv6-only` reject (rc2) | ✅ | — |
| `egress-interface`                    | ✅             | —              |
| `dns-ip-preference` / custom DNS      | ✅             | —              |
| TCP Fast Open (Linux only)            | ✅             | ✅             |
| `http` / `tls` obfs                   | — *(removed in v6)* | — *(removed in v6)* |
| QUIC proxy mode                       | — *(v5 only)*  | — *(v5 only)*  |

## Protocol versions

Snell has two wire generations, and v6 itself shipped four betas (b1–b4) and two
release candidates (rc, rc2) before the final v6.0.0 — only b1 is
**wire-incompatible** with the rest; b2/b3/b4/rc/rc2/v6.0.0 all share one wire. The client and server must agree on the
version (and, from v6.0.0b3 on, on the `mode`). Here is the whole landscape and
what to pick.

### v4 / v5 — the original AEAD wire

v4 and v5 share **the same TCP wire format**: a per-direction 16-byte salt,
then AES-128-GCM frames (`Argon2id` key) with per-frame padding and a
padding↔ciphertext swap for traffic-shape obfuscation. v5 adds **Dynamic Record
Sizing** (the frame-size ramp-up) and the server-side **QUIC proxy mode**; on
the TCP wire a v4 client and a v5 client are indistinguishable. This is the
**default** — select with `version = v4` or `version = v5` (client); the server
speaks v5 unless a `--v6*` flag is passed.

### v6 — the PSK-derived obfuscation wire

v6 keeps the v4/v5 *inner* request/response protocol untouched but replaces the
**outer** framing with a per-deployment profile derived entirely from the PSK:
the salt is scattered into a permuted region instead of sent as a prefix, every
frame is preceded by a random header-AAD run, and data frames carry a
deterministic padding keystream plus a padding↔ciphertext swap. The crypto
(`Argon2id` → AES-128-GCM) and the inner protocol are unchanged from v4/v5.

Seven releases exist; only b1's wire stands apart — b2/b3/b4/rc/rc2/v6.0.0
share one wire. The binary **only runs the latest** — `--v6` (server) /
`version = v6` (client) always speak v6.0.0:

| Release | What changed on the wire | Selectable in the binary? | Status |
| ---- | ------------------------ | ------------------------- | ------ |
| **b1** | first v6: shaping PRF is keyed-**BLAKE2b**; CPU-heavy, single-core-bound in the official C server | no | abandoned (code retained for reference/tests) |
| **b2** | shaping PRF swapped to a fast integer hash (wyhash + splitmix64); static binary; multi-core. **Different PSK-derived values than b1** | no (its wire == the default b2+ wire) | superseded |
| **b3** | **identical wire to b2**, plus the new `mode` selector (see below) | no (its wire == v6.0.0) | superseded |
| **b4** | **identical wire to b3** — binary-only: dependency refresh, UPX self-extractor removed (now ships unpacked, ~2.85 MB), internal UDP-forwarding fix | no (its wire == v6.0.0) | superseded |
| **rc** | **identical wire to b4** — fixes a bug where the first few UDP packets could be truncated when forwarding starts (server-internal) | no (its wire == v6.0.0) | superseded |
| **rc2** | **identical wire to rc** — returns a clear `IPvN target is disabled by server configuration` error when a client targets an IP-literal of a family disabled by `dns-ip-preference` (`ipv4-only` / `ipv6-only`) | no (its wire == v6.0.0) | superseded |
| **v6.0.0** | **the rc2 binary promoted unchanged** (identical sha256). OpenSnell now also matches its config handling: multi-address `listen`, PSK must be 12–255 bytes | **yes** — `--v6` / `version = v6` | **current / only selectable** |

Rationale: b1 is wire-incompatible and obsolete, and the b2→v6.0.0 default wire is
byte-identical, so there is no reason to run anything but the latest. The binary
therefore exposes a single v6 selector that always tracks the newest release
(v6.0.0 today; `--v6` will follow later releases). The b1 and b2
derivation algorithms stay in the package (`v6_profile.go` / `v6b2_profile.go`,
exercised by the tests), but are deliberately **not** selectable from the CLI. An
old `version = v6b1` / `v6b2` in a client config is accepted with a deprecation
warning and run as the latest wire.

We confirmed the wire is unchanged by static-analyzing the official rc/rc2 Linux
binaries directly (they ship unpacked since b4): every distinctive b2-profile
constant — the 24-byte seed prefix, all seven family constants, and the
PRF/splitmix magics — is byte-identical in rc and rc2, and the rc→rc2 diff is
only the new IPv4/IPv6-disabled error strings. Interop was then verified live
against the official `snell-server v6.0.0rc2` (Aug 7 2026): our client completes
real TCP (HTTPS) and UDP-over-TCP fetches through it, both on loopback and
cross-host, and our server reproduces rc2's disabled-family rejection.

### v6.0.0b3 `mode`

b3's only addition is a `mode` knob that selects how much of the obfuscation/
encryption stack is applied. It **must match on both ends** (empty = `default`):

| `mode` | Encryption | Obfuscation | On the wire | Use when |
| ------ | ---------- | ----------- | ----------- | -------- |
| `default` | AES-128-GCM | full (b2 shaped wire) | salt scatter + header-AAD + padding/swap | normal use — GFW-resistant |
| `unshaped` | AES-128-GCM | none | plain 16-byte salt + bare AEAD frames; "looks completely random", ~10 % faster | you want max throughput and only need encryption |
| `unsafe-raw` | none | none | cleartext length-framed; no salt/tag | **only** inside an already-secure network (intranet / nested tunnel) |

Set it with the `mode` config key **or** the `--mode` startup flag (the flag
overrides the file) on both `snell-server` and `snell-client`. The full
byte-level wire spec for each mode is in
[`docs/snell-v6b3-mode.md`](docs/snell-v6b3-mode.md).

> **Compatibility note:** the `default` mode is byte-identical across
> b2/b3/b4/rc/rc2/v6.0.0, so a v6 client and a b3/b4/rc/rc2/**v6.0.0** `default` server
> interoperate with no config change — verified live against the official
> **rc2** server (TCP HTTPS + UDP-over-TCP, loopback and cross-host), including a
> handshake identical on the wire to b2. b4/rc/rc2 are binary-only / bug-fix
> releases (deps refresh, UPX removed, a UDP-forwarding truncation fix, and the
> rc2 disabled-family error message) and change nothing on the wire.

## Install

### One-line server installer (Linux + systemd)

```sh
bash <(curl -fsSL https://s.ee/opensnell)
```

The interactive installer:

- Lets you pick between **OpenSnell** (default, GPLv3, all-platform) or
  the **official Surge `snell-server v5.0.1`** (closed-source, Linux only).
- Generates a random PSK with `openssl` if you leave it blank.
- Picks an unused random port in `10000–60000` if you leave the port blank.
- Writes `/etc/snell/snell-server.conf`, installs a systemd unit
  (`snell-server.service`), opens the port in UFW / firewalld if either
  is active, and starts the service.
- Re-run with `reconfigure`, `update`, `uninstall`, `start`, `stop`,
  `restart`, `status`, or `info` — see `./install.sh help`.

### Docker / Docker Compose

The server image is published to GHCR as
`ghcr.io/missuo/opensnell-server` (multi-arch: `linux/amd64` and
`linux/arm64`). All configuration is supplied via environment variables
— the entrypoint materializes `snell-server.conf` from them at start.
If `SNELL_PSK` is left blank, a random PSK is generated and printed to
the container logs on first start.

```yaml
# compose.yaml
services:
  snell-server:
    image: ghcr.io/missuo/opensnell-server:latest
    container_name: snell-server
    restart: unless-stopped
    ports:
      - "2333:2333/tcp"
      - "2333:2333/udp"
    environment:
      SNELL_LISTEN: "0.0.0.0:2333"
      SNELL_PSK: ""           # leave blank to auto-generate
      SNELL_OBFS: "off"
      SNELL_UDP: "true"
      SNELL_QUIC: "true"
      SNELL_IPV6: "true"
      SNELL_TFO: "false"
      # SNELL_EGRESS_INTERFACE: "eth0"
      # SNELL_DNS: "1.1.1.1, 8.8.8.8"
```

```sh
docker compose up -d
docker compose logs snell-server   # grab the generated PSK if you left it blank
```

Or with plain `docker run`:

```sh
docker run -d --name snell-server --restart unless-stopped \
  -p 2333:2333/tcp -p 2333:2333/udp \
  -e SNELL_PSK=your-shared-secret \
  ghcr.io/missuo/opensnell-server:latest
```

Tagged releases are available as `:1.0.3`, `:1.0`, `:1`, etc.

### Build from source

```sh
go build -o snell-server ./cmd/snell-server
go build -o snell-client ./cmd/snell-client
```

Or fetch directly:

```sh
go install github.com/missuo/opensnell/cmd/snell-server@latest
go install github.com/missuo/opensnell/cmd/snell-client@latest
```

## Server configuration

`snell-server.conf` — pass via `-c <path>`. All keys live under the
`[snell-server]` section. The wire version is chosen by the **`--v6` startup
flag** (which runs the latest v6 release, v6.0.0), not the config file.

### Minimal config (works for both v5 and v6)

```ini
[snell-server]
listen = 0.0.0.0:2333
psk = your-shared-secret
```

Run it as v5 (default) or v6 (`--v6`) — see [Run](#run) below. This is the only
config most deployments need.

### All parameters

Each key is tagged with the wire(s) it applies to. **A key meant for the other
wire is ignored with a warning** (the server still starts and runs), so a single
config can be shared across versions. Tags: `[both]` = v4/v5 + v6, `[v5]` =
v4/v5 only, `[v6]` = v6 only.

```ini
[snell-server]

; [both] Required. Bind address(es). 0.0.0.0:<port> for any source, or
; 127.0.0.1:<port> behind a reverse proxy. Use [::]:<port> for dual-stack.
; Separate several addresses with commas, e.g. 0.0.0.0:2333,[::]:2333.
listen = 0.0.0.0:2333

; [both] Required. Pre-shared key, raw UTF-8 (NOT base64), must match the client.
; On v6 it must be 12–255 bytes (the server refuses to start otherwise).
psk = your-shared-secret

; [v6] Encryption mode. Default `default`. MUST match the client. Also
; settable via the --mode flag (flag overrides this key).
;   default     — obfuscation + AES (the shaped b2→v6.0.0 wire)
;   unshaped    — AES only, no obfuscation (~10% faster, "looks random")
;   unsafe-raw  — no encryption and no obfuscation, cleartext-framed;
;                 ONLY for already-secure networks (intranet / nested tunnel)
mode = default

; [v5] Obfuscation layer: off | http | tls. Default off. v6 has its own
; built-in shaping and removed this layer (ignored with a warning on v6).
obfs = off

; [both] Accept UDP-over-TCP from clients (snell's datagram-in-stream). Default true.
udp = true

; [v5] QUIC proxy mode. Default true. Listens on UDP/<port> and forwards
; snell-wrapped QUIC for HTTP/3 acceleration with Surge (`block-quic=off`).
; v6 has no QUIC envelope, so this is ignored (no UDP listener) on v6.
quic = true

; [both] Bind all outbound sockets to this interface (SO_BINDTODEVICE on
; Linux, IP_BOUND_IF on macOS). Default empty (host default routing).
egress-interface =

; [both] Outbound DNS-result IP preference (v6's canonical key; alias
; `ipv-preference`). Controls whether upstream dials prefer/restrict IPv4 vs
; IPv6. Values: default | prefer-ipv4 | prefer-ipv6 | ipv4-only | ipv6-only.
; The official server's aliases are also accepted: first-result = default,
; ipv4-preferred = prefer-ipv4, ipv6-preferred = prefer-ipv6,
; only-ipv4 = ipv4-only, only-ipv6 = ipv6-only.
; `prefer-ipv4` / `prefer-ipv6` try the preferred family first and fall back to
; the other; `ipv4-only` / `ipv6-only` restrict to one family, and a client
; targeting an IP literal of the disabled family is rejected with a clear
; "IPvN target is disabled by server configuration" error (snell-server
; v6.0.0rc2). `default` lets the resolver decide.
dns-ip-preference = default

; [both] Deprecated boolean alias of `dns-ip-preference`, kept for v5-era
; compatibility: false => ipv4-only, true => default. If both are set,
; `dns-ip-preference` wins. Only affects outbound; inbound is set by `listen`.
ipv6 = true

; [both] Comma-separated upstream DNS servers for resolving requested
; hostnames. Default empty (system resolver). Each is an IP with optional :port.
dns =

; [both] TCP Fast Open (RFC 7413), Linux only. Default false. Saves one RTT
; per fresh TCP. Needs `sysctl -w net.ipv4.tcp_fastopen=3`. No-op elsewhere.
tfo = false
```

### Run

```sh
./snell-server -c snell-server.conf            # v5 (default), info logs
./snell-server -c snell-server.conf -v         # v5, debug logs
./snell-server -c snell-server.conf --v6       # v6 (latest release, v6.0.0)
./snell-server -c snell-server.conf --v6 --mode unshaped   # v6 (latest, v6.0.0) unshaped mode
```

v6 is strictly opt-in via `--v6` (no config key); without it the server speaks
v5. `--v6` always runs the latest v6 release (v6.0.0) — see
[Protocol versions](#protocol-versions). `--mode` applies on the v6 wire and
must match the client.

A minimal systemd unit might look like:

```ini
[Unit]
Description=OpenSnell server
After=network.target

[Service]
ExecStart=/usr/local/bin/snell-server -c /etc/snell/snell-server.conf
Restart=on-failure
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
```

## Client configuration

`snell-client.conf` exposes a local **SOCKS5** proxy (TCP CONNECT plus
UDP ASSOCIATE) and tunnels every accepted request through a snell server.
For QUIC/HTTP-3 use Surge as the front-end — this client is for tools
that already speak SOCKS5 (`curl --socks5-hostname`, browser proxy
settings, application SOCKS5 hooks, etc.).

### Minimal config (works for both v5 and v6)

```ini
[snell-client]
listen = 127.0.0.1:1080
server = your-server.example.com:2333
psk = your-shared-secret
version = v5          ; or v6 for the Snell v6 wire
```

### All parameters

Same convention as the server: each key is tagged `[both]`, `[v5]` (v4/v5 only),
or `[v6]` (v6 only), and **a key for the other wire is ignored with a warning**.

```ini
[snell-client]

; [both] Required. Local SOCKS5 listener. Bind to 127.0.0.1 unless you really
; mean to expose the proxy to the LAN.
listen = 127.0.0.1:1080

; [both] Required. Remote snell server, host:port.
server = your-server.example.com:2333

; [both] Required. Pre-shared key, must match the server's `psk` byte-for-byte.
psk = your-shared-secret

; [both] Wire this client speaks. Default v5. Must match the server.
;   v4 — explicit v4 client
;   v5 — explicit v5 client (v4 and v5 share one TCP wire, so this is informational)
;   v6 — Snell v6 (always the latest release, v6.0.0); pair with `mode` below
; (Old v6b1 / v6b2 values are accepted but deprecated — they run the latest v6.)
version = v5

; [v6] Encryption mode. Default `default`. MUST match the server. Also settable
; via --mode (flag overrides this key).
;   default     — obfuscation + AES (the shaped b2→v6.0.0 wire)
;   unshaped    — AES only, no obfuscation (~10% faster)
;   unsafe-raw  — no encryption and no obfuscation (secure networks only)
mode = default

; [v5] Obfuscation layer: off | http | tls. Default off. Must match the server.
; v6 removed this layer (built-in shaping replaces it) — ignored with a warning on v6.
obfs = off

; [v5] Host header / SNI for the http/tls obfs layer. Default: the server hostname.
obfs-host = bing.com

; [both] Reuse upstream TCP across SOCKS5 requests (snell's CommandConnectV2).
; Default false. Recommended on for short HTTP requests.
reuse = true

; [both] TCP Fast Open on outbound dials. Default false. Linux only — see the
; server-side `tfo` notes for the kernel sysctl requirement.
tfo = false

; [both] SOCKS5 username/password authentication (RFC 1929) on the local
; listener. Leave BOTH empty (the default) for an unauthenticated listener —
; fine when bound to 127.0.0.1. Set BOTH to require credentials, which you
; want whenever `listen` is a non-loopback address or reached through a NAT
; port-forward. Setting only one is a config error. Credentials are compared
; in constant time; the password is a plain shared secret (no `@`-suffix or
; other in-band syntax is interpreted). SOCKS5 does not authenticate UDP
; datagrams, so a UDP ASSOCIATE relay is bound to the address the client
; reached the listener on and only serves that client's source address.
username =
password =
```

### Run

```sh
./snell-client -c snell-client.conf            # info level logs
./snell-client -c snell-client.conf -v         # debug level logs
./snell-client -c snell-client.conf --mode unshaped   # override the config `mode`
```

The `version` (`v4` / `v5` / `v6`) and `mode` are normally set in the config
file; `--mode` is an optional override. Both must match the server — see
[Protocol versions](#protocol-versions).

### Example end-to-end smoke test

```sh
# In another terminal, with snell-client running on 127.0.0.1:1080:
curl -sS --socks5-hostname 127.0.0.1:1080 https://www.cloudflare.com/cdn-cgi/trace
# Expect a body whose `ip=` line shows the snell-server's egress IP.
```

## Using OpenSnell server with Surge (recommended for QUIC/HTTP-3)

In your Surge config, add the server as a snell proxy with `version=5`
and disable Surge's per-connection QUIC block:

```ini
[Proxy]
my-snell = snell, your-server.example.com, 2333, psk=your-shared-secret, version=5, tfo=true, block-quic=off
```

When Surge dispatches an HTTP/3 connection through `my-snell`, it wraps
the first 1–2 QUIC Initial packets in the snell envelope (containing
the target SNI/host so it's hidden on the wire) and then forwards the
rest as raw QUIC — handled by `snell-server`'s `ServeQUIC` loop.

## Protocol notes

### TCP frame layout (v4 / v5)

- **Key derivation**: `argon2id(psk_utf8, salt, t=3, m=8 KiB, p=1)` →
  32 bytes; the first 16 are the AES-128-GCM key.
- Per-direction 16-byte random salt, sent once before the first frame.
- Each frame: a 7-byte plaintext header
  `[type=4, 0, 0, padLen_be, payloadLen_be]` is AEAD-sealed (nonce=N),
  followed by `padLen` bytes of padding and an AEAD-sealed payload
  (nonce=N+1). The nonce counter is a 12-byte little-endian increment.
- Bytes at even indices of the padding region are swapped with the
  leading bytes of the payload ciphertext (see `swapPadding`), so the
  raw padding bytes never appear contiguously on the wire.
- The first frame on every stream carries an extra `0x100..0x1FF`-byte
  padding chosen so the overall ones/zeros ratio of
  salt+padding+ciphertext stays within a "natural" range; later frames
  scale the maximum payload up from a small initial size to
  `MaxPayloadLength`, then reset after a 30 s idle window (this is
  v5's **Dynamic Record Sizing** optimization).

### QUIC envelope layout (v5 only, client → server, first packet of a flow)

```
[salt(16B random)]
[AEAD-Seal(K, nonce=0, [0x04, 0, 0, padLen_be, payloadLen_be]) || 16B tag]
[padding(padLen)]
[AEAD-Seal(K, nonce=1, request_header || inner_QUIC_packet) || 16B tag]

request_header = [0x01, 0x01, 0x00, hostlen, host, port_be]
K              = Argon2id(psk_utf8, salt, 3, 8 KiB, 1, 32)[:16]
AEAD           = AES-128-GCM
```

After the server decodes the first envelope and records the
`(client_src, upstream)` mapping, every subsequent UDP packet in either
direction is forwarded as **raw QUIC** with no additional snell framing.

This format was reverse-engineered against the official Surge
`snell-server v5.0.1` by capturing real HTTP/3 traffic from a Surge
client and decrypting with the configured PSK; see
`components/snell/quic.go` and `components/snell/quic_test.go` (the
unit test includes a real captured 1359-byte envelope as a fixture).

## Performance

We benchmarked OpenSnell against the official `snell-server v5.0.1` (the
same closed-source binary that ships behind the Surge client) on two
co-located Linux hosts: one host runs **both** servers on different
ports so the upstream link, kernel, and CDN cooldown apply equally;
the other host runs two snell-client instances pointed at each. All
traffic goes through SOCKS5 via `curl --socks5-hostname` to the same
upstream URL.

### Method

Three phases, each run sequentially (never simultaneously) with a
several-second pause between subjects so the upstream CDN doesn't
throttle one side of the comparison:

1. **Latency** — 50 sequential requests to a tiny endpoint
   (`cloudflare.com/cdn-cgi/trace`, ~200 B response). Measure
   `time_connect`, TTFB, and total via `curl -w`.
2. **Concurrent throughput** — N = 2, 4, 8 parallel downloads of a
   10 MB file. Measure aggregate MB/s = total bytes ÷ wall clock.
3. **Packet inspection** — `tcpdump` server-side during a single
   10 MB download per variant; count full TCP segments vs. empty ACKs.

### What the official binary actually is

We disassembled the official `snell-server-v5.0.1-linux-amd64`
(1.2 MB, statically linked, section headers stripped). String
analysis shows it is built with **GCC**, links **libuv** (the same
async-I/O library curl and Node.js use), and uses **OpenSSL**'s
AES-NI GCM implementation (the distinctive `GCM module for x86_64`
string is present). In short: **C/C++ + libuv + OpenSSL**. That
matters because libuv runs the whole proxy on a single event-loop
thread — no per-connection goroutine, no GMP scheduling, no GC.

### Initial finding (OpenSnell v1.0.1)

| Metric                                       | OpenSnell v1.0.1 | Official v5.0.1 | Δ           |
| -------------------------------------------- | ---------------: | --------------: | ----------- |
| TTFB median                                  |       within noise |   within noise | ~0          |
| Single-stream throughput                     |               tied |            tied | ~0          |
| **N = 8 concurrent throughput**              |       **6.49 MB/s** |  **8.46 MB/s** | **−30 %**   |
| Empty ACKs over a 10 MB transfer             |              1444 |            1084 | **+33 %**   |

Single-stream and latency were already on par with the official
server. The gap was concentrated in concurrent throughput.

### Root cause

`v4Reader.readFrame()` deserialises every snell frame with **two
distinct `io.ReadFull` calls** — one for the 23-byte AEAD'd frame
header, one for padding + payload + tag — and the underlying
`net.Conn` was being read directly, with no userspace buffering. At a
typical frame size of ~1.5 KB, a 10 MB transfer touches ~7300 frames
and therefore costs **~14 000 `recv()` syscalls per direction**.

Two things follow from that:

1. **Empty ACKs.** Linux delays ACKs when an application drains the
   receive buffer in big bursts, but issues them more aggressively
   when the buffer is drained through many small reads. Two syscalls
   per frame == many small reads == defeat delayed-ACK == ~33 % more
   empty ACKs on the wire than the C reference.
2. **Concurrent throughput.** Each snell connection runs two
   goroutines (one per direction). At N = 8 concurrent SOCKS5 sessions
   that is 16 goroutines, each doing thousands of small syscalls and
   trading off through Go's runtime scheduler. libuv pays none of that
   — its single epoll-driven thread can absorb new TCP data at full
   rate.

### Fix

One line:

```go
// components/snell/v4.go — initReader()
c.r = &v4Reader{Reader: bufio.NewReaderSize(c.Conn, 64*1024), aead: aead}
```

A 64 KB read-side buffer pulls ~40 max-sized snell frames into
userspace per `recv()`, cutting syscalls on the read path by roughly
~90×. This is a wire-format-transparent change: the v4 frame parser
still sees the exact same byte stream, just delivered through fewer
syscalls.

### After OpenSnell v1.0.2

| Metric                                       | OpenSnell v1.0.2 | Official v5.0.1 | Δ           |
| -------------------------------------------- | ---------------: | --------------: | ----------- |
| TTFB median                                  |          17.9 ms |        17.1 ms  | +4.7 %      |
| TTFB p95                                     |          25.4 ms |        24.5 ms  | +3.7 %      |
| N = 2 throughput                             |      43.48 MB/s  |    44.44 MB/s   | −2.2 %      |
| **N = 8 throughput**                         |   **47.34 MB/s** |  **48.19 MB/s** | **−1.8 %**  |
| Empty ACKs over a 10 MB transfer             |             2596 |           2343  | **+10.8 %** |

The concurrent throughput gap collapsed from **−30 %** to **−1.8 %**,
and the empty-ACK excess dropped from **+33 %** to **+10.8 %**. The
remaining ~11 % ACK excess and ~2 % throughput delta is plausibly
attributable to Go's runtime overhead vs. a hand-written C event
loop — and below the noise floor of any realistic workload.

### Takeaway

On Surge's published wire (snell v5), OpenSnell's `snell-server`
runs at **roughly 98 % of the official C reference under concurrency**
and is **indistinguishable in latency**. The bufio fix is `+9/−1`
lines in `components/snell/v4.go` — a useful reminder that profiling
the read path (and not just application logic) is where most of the
gap to a native C/libuv implementation lives.

### v6: where the comparison flips

Snell v6 adds a mandatory, **CPU-heavy per-frame shaping layer** (a
BLAKE2b padding keystream — ~22 hashes for a ~700 B pad — plus a
padding↔ciphertext swap, on top of AES-GCM). To isolate what that costs,
we benchmarked **v5 and v6 side by side on the same two co-located hosts**
(1.2 ms RTT): one host runs all four servers (official + OpenSnell, in v5
and v6), the other runs OpenSnell clients pointed at each, fetching a
local 10 MB file through SOCKS5. Three rounds, 8/8 full downloads each.

| Concurrent throughput | v5 official | v5 OpenSnell | v6 official | v6 OpenSnell |
| --------------------- | ----------: | -----------: | ----------: | -----------: |
| N = 2                 |   48.4 MB/s |    47.5 MB/s |   25.4 MB/s |    46.8 MB/s |
| N = 4                 |   49.4 MB/s |    49.2 MB/s |   27.1 MB/s |    51.2 MB/s |
| **N = 8**             | **50.5 MB/s** | **50.9 MB/s** | **27.1 MB/s** | **49.5 MB/s** |
| Latency median (tiny) |     3.76 ms |      4.17 ms |     3.15 ms |      2.93 ms |

**In v5 all four numbers collapse onto the same ~50 MB/s ceiling** — v5
has no shaping, so both implementations are link-bound and identical.
Turning on v6 is what separates them: the official `snell-v6`
(**v6.0.0b1**) **pegs 100 % of one core** (it is single-threaded libuv,
now CPU-bound on the shaping) and **halves to ~27 MB/s**, flat across
N = 2/4/8. OpenSnell's Go server spreads connections across all cores,
**absorbs the same shaping cost, and stays at the ~50 MB/s v5 ceiling**.
Single-stream latency is RTT-bound (~3–4 ms) and indistinguishable across
all four. (Beta 2 fixes exactly this single-core bottleneck — see below.)

**Caveat:** this is a multi-core result, and the v6 win comes entirely
from Go's scheduler spreading the heavier per-frame crypto across cores.
On a single-core host both servers would be CPU-bound on the same one
core, and the official's hand-tuned C would likely edge back ahead — so
read this as "OpenSnell scales v6 across cores," not "OpenSnell's crypto
is faster per core."

OpenSnell emits the **exact** official v6 padding (length, deterministic
keystream content, and the block/periodic swap, all closed-form from the
PSK — see `docs/snell-v6-wire.md` and `components/snell/v6_shape.go`), so
its wire is byte-indistinguishable from the official server and is
accepted by the unmodified `snell-server v6.0.0b1`.

### v6.0.0b2: the official server fixes the single-core bottleneck

Beta 2 (Jun 2026) addresses exactly the b1 problems above. Reverse-engineering
the binary (see `docs/snell-v6b2-derivation.md`) shows three changes, none of
which touch the v4/v5 *inner* protocol or the AES-128-GCM / Argon2id crypto:

1. **Static linking** — b1 dynamically needed `libsodium`, OpenSSL `libcrypto`,
   `libuv`, and `c-ares` (the "extra dependencies"); b2 bundles them in
   (137 KB → 2.8 MB), so it runs out of the box.
2. **The profile PRF was swapped from keyed-BLAKE2b to a fast integer hash**
   (wyhash + splitmix64) — removing b1's per-frame BLAKE2b cost center.
3. **Multi-core** — libuv 1.33 → 1.48 (io_uring), multiple event-loop workers
   bound with `SO_REUSEPORT` and pinned across cores.

**⚠️ b2 is wire-incompatible with b1** — the swapped PRF changes every
PSK-derived value. The b2 wire is what `--v6` / `version = v6` now speak (b3
keeps it byte-identical and only adds `mode`), so b1 and the explicit b2 selector
are no longer exposed by the binary (their derivation code stays for
reference/tests; see [Protocol versions](#protocol-versions)). Validated
end-to-end against the unmodified `snell-server v6.0.0b2` (a 200 KB echo
round-trips byte-exact through it).

Benchmarked all five servers on two co-located hosts (server = 4 cores, client =
2 cores, same datacenter, ~3 ms RTT), OpenSnell client driving each.

**Realistic (network-bound at ~52 MB/s), N = 8 concurrent:**

|              | official v5 | official **b1** | official **b2** | OpenSnell v5 | OpenSnell v6 (b2) |
| ------------ | ----------: | --------------: | --------------: | -----------: | ----------------: |
| Throughput   |   52.6 MB/s | **29.8 MB/s**   |       51.0 MB/s |    52.6 MB/s |          50.9 MB/s |
| Server CPU   |       6 %   | **62 % (1 core)** |         10 % |       18 %   |        **9 %**     |
| Peak RSS     |      10 MB  |          17 MB  |          11 MB |       15 MB  |            13 MB  |

b1 is the only server that fails to reach the ~52 MB/s link ceiling — it tops out
at ~30 MB/s burning a single core. b2 reaches the ceiling at **~10 % CPU**, and
OpenSnell's v6 server now matches it at **9 %** (down from 22 % before the
allocation-free hot-path rework).

**Localhost ceiling (network removed, server pinned to 2 cores, single client
core driving):**

|             | official **b1** | official **b2** | OpenSnell v6 (b2) | official v5 |
| ----------- | --------------: | --------------: | ----------------: | ----------: |
| Throughput  | **~48 MB/s**    |       ~465 MB/s |         ~560 MB/s |   ~530 MB/s |
| Server CPU  | **~99 % of 1 core** |       ~90 % |            ~80 %  |       ~50 % |
| Peak RSS    |          15 MB  |          13 MB  |             14 MB |     12 MB   |

Throughput is **client-bound** here (one client core saturates first, so all of
b2 / v6 / v5 land at the same rig ceiling); the meaningful per-server metric is
**server CPU**. b1 is the exception — it is single-core-saturated at ~48 MB/s and
never reaches the ceiling no matter how many cores it has.

**The headline:** with the **allocation-free v6 hot path**, OpenSnell's server now
matches official b2 on both throughput and CPU. The frame writer/reader build each
frame in one reused per-connection buffer and seal/open the AEAD *in place*, so a
16 KB frame is no longer allocated-then-copied twice — steady-state allocations
dropped from ~7 per frame to **0**. Measured back-to-back, that cut OpenSnell's
server from **~128 % of a core and 25 MB RSS** (earlier build) to **~80 % and
14 MB** at the same throughput — roughly halving per-byte CPU and bringing it in
line with the hand-tuned C server. Official v5 stays the leanest (~50 %) because it
has no per-frame shaping layer at all. Latency is RTT-bound (~3 ms) across all.

For b2, OpenSnell reverses and emits the official padding too — fully, for both
small and large frames. The salt scatter, header-AAD sizing, the three swap modes
(including mode 2's keyed per-round phase), the write-target bucket policy
(including mode 2's per-frame jitter), and the padding-length cap are all byte-exact:
across 24 PSKs spanning every swap-mode and write-mode, our padLen prediction matches
the official server's emitted padLen on **every** frame (692/692), and a full HTTP
fetch interoperates for all 24. OpenSnell's b2 traffic is byte-indistinguishable
from the official server on the wire. See `docs/snell-v6b2-derivation.md`.

### v6.0.0b3: the `mode` selector (no wire/crypto change)

Beta 3 (Jun 2026) does **not** change the b2 crypto or shaping — its `default`
mode is byte-identical to b2 (verified live: our b2-profile client interoperates
with a b3 `default` server unchanged, and the handshake is the same size on the
wire as b2). b3's contribution is the `mode` knob, which lets you trade
obfuscation for throughput:

- `default` — the full shaped wire (== b2). GFW-resistant; the normal choice.
- `unshaped` — strips the salt scatter, header-AAD, and padding/swap, leaving
  plain AES-128-GCM frames. Surge documents this as **~10 % faster**; "the
  encrypted traffic appears completely random."
- `unsafe-raw` — drops encryption entirely (cleartext length-framed). For
  already-secure networks only.

Both new modes were reverse-engineered and validated live against the official
`snell-server v6.0.0b3` in all three modes. See `docs/snell-v6b3-mode.md` for
the byte-level wire spec of each.

### v6.0.0b4: binary-only, wire-identical to b3

Beta 4 (Jun 2026) is a **binary-only** release — its changelog is three items,
none of which touch the wire: a UDP-forwarding fix (server-internal robustness),
a dependency-library refresh, and removal of the **UPX** self-extractor (so b4
ships unpacked, ~2.85 MB, vs b3's UPX-compressed ~1.25 MB — a bonus for future
reverse-engineering). Crypto, framing, and traffic-shaping are unchanged from
b2/b3.

Confirmed live against the official b4 server: our v6 client interoperates with
zero changes — TCP across 24 PSKs with a 300 KB multi-frame echo (24/24), plus
UDP-over-TCP, where b4's wire-observable behavior is byte-identical to b2 (same
~7180-byte proxied-datagram cap, same handling beyond it). The UDP-forwarding
"fix" therefore changed nothing OpenSnell has to adapt to.

### v6.0.0rc / rc2: bug fixes and a clearer error (no wire/crypto change)

The two release candidates keep the b2 wire byte-for-byte. We confirmed this by
static-analyzing the official Linux binaries directly (unpacked since b4): every
distinctive b2-profile constant — the 24-byte BLAKE2b seed prefix
(`8d41a7…77ac`), all seven per-family constants, and the wyhash/splitmix PRF
magics — appears byte-identical in both `rc` (Jul 21 2026) and `rc2` (Aug 7
2026), and the whole `rc → rc2` string-table diff is just the build date and the
new IPv4/IPv6-disabled error messages.

- **rc** fixes a server-internal bug where *the first few UDP packets could be
  truncated when forwarding starts*. OpenSnell's UDP relay reads one whole snell
  frame per datagram into a max-payload-sized buffer, so it never had this
  truncation; nothing to change. Verified with a live DNS-over-UDP round-trip
  through the official rc2 server (loopback and cross-host).
- **rc2** adds a clear rejection when a client CONNECTs (or sends a UDP datagram)
  to an **IP-literal target whose family is disabled** by `dns-ip-preference`.
  Under `ipv4-only` an IPv6 literal is refused with `IPv6 target is disabled by
  server configuration`; under `ipv6-only` an IPv4 literal gets the symmetric
  message — instead of the previous cryptic dial failure. OpenSnell's server now
  does the same (`components/snell/server.go`), verified to match the official
  rc2 server's behavior live (it logs `IPv6 target …:80 rejected: IPv6 is
  disabled by server configuration`; ours logs the equivalent and returns the
  same client-facing string).

Interop verified live against the official `snell-server v6.0.0rc2`: our v6
client completes real HTTPS and UDP-over-TCP fetches through it on both loopback
and cross-host, and our server reproduces the rc2 disabled-family rejection.
`--v6` / `version = v6` reported `v6.0.0rc2` until the final release.

### v6.0.0: the final release (rc2 promoted unchanged)

The final **v6.0.0** download (`snell-server-v6.0.0-*.zip`) is byte-for-byte
the rc2 binary (identical sha256, build *Aug 7 2026*), so the wire and the rc2
behavior above carry over unchanged. Re-verified against it in all three
`mode`s: TCP (16 PSKs per mode, 600 KB multi-frame download, with and without
reuse), UDP-over-TCP, and padding lengths for every server frame (1325/1325
matched our model). Also re-tested across the public Internet (Seattle server ↔
Los Angeles client, 20 MB down / 3 MB up plus UDP per mode).

Two config behaviors of that binary were not covered by the rc2 alignment.
OpenSnell now matches both:

- **Multi-address `listen`**: `listen = 0.0.0.0:7177,[::]:7177` binds every
  comma-separated address. With more than one address, IPv4 and IPv6 literals
  bind to their own family, so the same port on `0.0.0.0` and `[::]` works.
- **PSK length**: on the v6 wire the server rejects a `psk` shorter than 12
  or longer than 255 bytes, like the official one. v5 is unaffected.

`--v6` / `version = v6` now reports `v6.0.0`.

### v6.0.0: interop hardening (differential audit vs the official binary)

A later differential audit — OpenSnell and the official `snell-server v6.0.0`
run side by side, probed with a frame-level client and a live Surge v6 client —
found and fixed these behaviors so OpenSnell matches the official binary:

- **Padded half-close (`default` mode).** The official server *and* the Surge
  client pad the zero-chunk half-close frame: `[header-AAD][sealed header
  padLen=N, payLen=0][N padding bytes]`, with no sealed payload and only the
  header consuming a nonce. OpenSnell's reader previously rejected a zero chunk
  that carried padding, which **silently broke reuse**: an OpenSnell client
  never actually reused a connection to the official server, and the OpenSnell
  server dropped a Surge `reuse=true` connection after the first request
  ("Read stream EOF"). The reader now consumes that padding, and the writer
  now **emits** it. Its length uses the data-frame shaping model without the
  payload tag, which matched the official `padLen` on most captured half-close
  frames; small half-close frames can still differ (the same small-frame gap the
  data-frame model has). Interop does not depend on it. `unshaped` /
  `unsafe-raw` half-close frames are unpadded, as before.
  **Upgrade both ends together:** an OpenSnell build from before this change
  rejects the padded half-close frame ("snell v6 zero chunk with padding"), so
  an old OpenSnell client against a new OpenSnell server (or the reverse) turns
  every half-close into an error and breaks reuse. Official server and Surge
  clients are unaffected.
- **Client reuse actually reuses.** The SOCKS relay reads each response to EOF,
  which consumes the server's zero chunk. The pooled connection's `Close` then
  waited for a *second* zero chunk, timed out after 500 ms and dropped the
  connection, so `reuse = true` never reused anything and added 500 ms to every
  request. It now remembers that the zero chunk was seen. On v6 the pool no
  longer caps a connection at two sessions (that cap mirrors the v5.0.1 server):
  the official v6.0.0 server served 5/5 sessions on one connection, with the
  frame index and chunk ramp carrying across sessions exactly as OpenSnell's.
- **Idle timeouts.** A connection that does not complete a valid request is
  dropped after 10 s, matching the official server's idle-handshake close
  (previously such a connection was held open indefinitely). A reuse-mode
  connection that sits idle between sessions is dropped after 3 minutes, the
  official server's value (measured: 180 s).
- **`dns-ip-preference` aliases.** `first-result`, `ipv4-preferred`,
  `ipv6-preferred`, `only-ipv4`, and `only-ipv6` are accepted as the official
  server spells them (previously silently treated as `default`).
- **Upstream error codes.** Failures report the official server's compact codes
  with its short message, instead of the raw errno and Go's verbose error text
  (all measured live against the official binary): `6` connection refused,
  `5` connection timed out, `100` DNS Failed, `1` generic and disabled-family.
  An upstream that accepts and then closes before sending a byte gets `255`
  "end of file" for a clean close (`101` "Remote EOF" on a reuse session) and
  `4` "connection reset by peer" for an RST (previously reported as an
  established, empty tunnel).
- **Upstream connect timeout.** There is no application-level connect timeout
  any more (it was 5 s and answered `1`): like the official server, a
  black-holed target waits for the kernel (about 130 s of SYN retries on Linux)
  and then gets `5`. `ServerConfig.DialTimeout` still sets one explicitly.
- **Frame sizing (solved).** The streaming writer now replays the official
  v6.0.0 `chunk-*` policy exactly — `chunk-initial` ramp start, per-frame
  `chunk-step` increments clamped to `chunk-max`, the frame-0 `chunk-first`
  clamp, `chunk-bucket` picks in mode 1, and mode-2 jitter — all validated
  live against the official server across every chunk mode (zero per-frame
  violations, and the PSK-derived scalars match GDB dumps of the official
  binary's profile struct field-for-field), plus the extra ramp step after a
  multi-frame write, the ramp step the zero chunk takes, and the official
  256 KiB upstream read batch. A live
  differential against the official server is frame-for-frame identical in
  `(payLen, padLen)` on every controlled write sequence. See
  `docs/snell-v6-wire.md`.

One deliberate difference remains: `listen = 0.0.0.0:<port>` with a single
address keeps Go's dual-stack bind, where the official server binds IPv4 only.
The bind family is not visible on the wire, and narrowing it would silently drop
IPv6 clients of existing deployments after an upgrade.

`--license` prints the GPLv3 notice. `--wizard` and `--systemd` socket
activation are intentionally not implemented (the bundled `install.sh` generates
the config, and the shipped systemd unit uses `Type=simple`). A standalone
`PING` command is answered with a pong (the official closes the connection); the
reply is harmless and more compatible with mihomo-style health checks.

## Interop with the real Surge `snell-server`

Tested against `snell-server v5.0.1 (Nov 19 2025)`:

| Path                                | Result                                       |
| ----------------------------------- | -------------------------------------------- |
| Our client → real server, TCP       | ✅ 10/10                                      |
| Our client → real server, UDP-over-TCP | ✅ DNS round-tripped                       |
| Our client → real server, reuse     | ✅ 30 sequential + 20 parallel                |
| Our server, QUIC mode, real Surge envelope | ✅ unit test on a real capture          |
| HTTP/3 → our server → Cloudflare    | ✅ 5/5 (`ip=` echoes our server, `sni=plaintext`) |

## References

- [MetaCubeX/mihomo#2816](https://github.com/MetaCubeX/mihomo/pull/2816) —
  earlier reverse-engineered Snell v5 proposal (closed in favor of #2817);
  the description of the AEAD frame layout and padding interleave was the
  starting point for this implementation.
- [MetaCubeX/mihomo#2817](https://github.com/MetaCubeX/mihomo/pull/2817) —
  merged Snell v4/v5 outbound + inbound for mihomo; the TCP protocol
  layer here is a port of that code, adapted into a standalone
  server/client and stripped of v1/v2/v3 support.
- [Surge snell release notes](https://kb.nssurge.com/surge-knowledge-base/release-notes/snell) —
  upstream's published feature list per release.

## License

GPLv3 — see [LICENSE.md](LICENSE.md). Portions of the obfs, socks5, and
buffer-pool code originate from the open-snell / clash projects.
