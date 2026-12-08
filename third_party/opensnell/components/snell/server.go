/*
 * This file is part of opensnell.
 * SPDX-License-Identifier: GPL-3.0-or-later
 */

package snell

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/missuo/opensnell/components/obfs"
	"github.com/missuo/opensnell/components/utils"
	"github.com/missuo/opensnell/components/utils/pool"
)

// ServerConfig is the runtime configuration for Server.
type ServerConfig struct {
	Listen   string // host:port to bind on
	PSK      string // shared pre-shared key
	ObfsMode string // "", "off", "http", "tls"
	UDP      bool   // accept UDP-over-TCP requests
	// DialTimeout bounds each upstream connect. <= 0 leaves it to the kernel
	// (about 130 s of SYN retries on Linux), as the official server does: it
	// answers a black-holed target with code 5 "connection timed out" only
	// once the kernel gives up.
	DialTimeout time.Duration

	// HandshakeTimeout bounds the pre-handshake phase: a connection that does
	// not complete a valid request within it is dropped (matching the official
	// server's idle-handshake close). <= 0 uses defaultHandshakeReadTimeout.
	HandshakeTimeout time.Duration

	// ReuseIdleTimeout bounds how long a reuse-mode connection may sit idle
	// between sessions before the server drops it. <= 0 uses
	// defaultReuseIdleTimeout.
	ReuseIdleTimeout time.Duration

	// EgressInterface, when non-empty, forces all outbound sockets
	// (upstream TCP dials and UDP-over-TCP listeners) to be bound to the
	// named local interface. Useful when the server host has multiple
	// network paths and you want to pin egress to a specific one.
	//
	// Implemented via SO_BINDTODEVICE on Linux and IP_BOUND_IF on macOS.
	// Other platforms return an error if this field is set.
	EgressInterface string

	// QUIC enables snell v5's QUIC proxy mode on the same UDP port as
	// the TCP listener. When the server accepts a UDP packet whose
	// (src_ip, src_port) has no existing flow mapping, it tries to
	// decode it as an encrypted snell envelope wrapping a QUIC Initial
	// packet (which conveys the target host); once decoded, the
	// (src, dst) mapping is recorded and all subsequent UDP packets in
	// both directions are forwarded as raw QUIC.
	//
	// Defaults to true (matching the official Surge snell-server).
	// Disable only if you don't want the UDP port active at all.
	QUIC bool

	// IPv6 controls whether the server's outbound dials (upstream TCP
	// connects, UDP-over-TCP forwarders, QUIC proxy upstreams) are
	// allowed to use IPv6 addresses. When false, outbound is constrained
	// to "tcp4" / "udp4" — useful on hosts whose IPv6 path is broken or
	// you simply want to avoid AAAA lookups slowing down dial-time.
	//
	// Defaults to true (matching the official Surge snell-server's
	// `ipv6 = true`). Note this only affects outbound; what addresses
	// the server LISTENS on is controlled by `Listen`. This is the legacy
	// boolean toggle; IPPreference (when set) is the richer, canonical
	// form and takes precedence.
	IPv6 bool

	// IPPreference is the canonical outbound IP-family policy, mapping the
	// official `dns-ip-preference` directive (alias `ipv-preference`):
	// "default", "prefer-ipv4", "prefer-ipv6", "ipv4-only", or "ipv6-only".
	// Empty means fall back to the legacy IPv6 boolean above.
	//
	//   - ipv4-only forbids IPv6 targets/dials (outbound pinned to tcp4/udp4);
	//   - ipv6-only forbids IPv4 (outbound pinned to tcp6/udp6);
	//   - prefer-ipv4 / prefer-ipv6 allow both families but try the preferred
	//     one first, falling back to the other (see dialUpstreamTCP /
	//     resolveUDPTarget);
	//   - default lets the resolver / Go's dialer decide the order.
	//
	// When a client's CONNECT/UDP target is an IP literal of a forbidden
	// family (ipv4-only / ipv6-only), the server rejects it with a clear
	// "IPvN target is disabled by server configuration" error (matching
	// snell-server v6.0.0rc2) instead of letting the dial fail with a cryptic
	// message.
	IPPreference string

	// TFO enables TCP Fast Open (RFC 7413) on the inbound TCP listener
	// AND on outbound upstream TCP dials. With TFO, the client's first
	// data write can ride along in the SYN, eliminating one round-trip
	// per fresh TCP connection. Surge's per-proxy `tfo=true` configures
	// the same.
	//
	// Linux only for now (uses TCP_FASTOPEN and TCP_FASTOPEN_CONNECT
	// setsockopt). On other platforms the option is silently no-op
	// (macOS may still negotiate TFO transparently via its kernel
	// sysctl, but we don't actively force it). Off by default; before
	// enabling on Linux make sure
	// `cat /proc/sys/net/ipv4/tcp_fastopen` is `3` (or at least has the
	// server bit set: 2).
	TFO bool

	// V6 enables the Snell v6 wire protocol instead of v4/v5. v6 keeps the
	// same inner request/response protocol but replaces the outer AEAD framing
	// with a PSK-derived profile (salt scatter, header-AAD frames, padding
	// interleave). Off by default — the server speaks v5 unless `--v6` is
	// passed (matching the requirement that v6 be strictly opt-in).
	V6 bool

	// V6Variant pins which v6 beta profile to use: "b1" or "b2". Empty selects
	// the latest (b2). b1 and b2 are wire-incompatible (b2 swapped the
	// per-parameter PRF; see v6b2_profile.go). Only consulted when V6 is set.
	V6Variant string

	// Mode selects the Snell v6.0.0b3 encryption mode and MUST match the
	// client: "default" (obfuscation + AES), "unshaped" (AES only), or
	// "unsafe-raw" (cleartext). Empty maps to "default". See mode.go.
	Mode string

	// DNS, when non-empty, overrides the host's default resolver for
	// upstream hostname resolution. Each entry is an IP literal (v4 or
	// v6) with an optional `:port` suffix; if no port is given, 53 is
	// assumed. Servers are tried in order on each lookup until one
	// returns a response. When empty, the host's system resolver is
	// used (typically /etc/resolv.conf).
	//
	// Matches the official Surge snell-server `dns = …` directive
	// added in v4.1.0. Equivalent log line at startup is "effective
	// DNS: <addr>" for each configured server.
	DNS []string
}

// Server is a snell v4/v5 server. Use NewServer + Serve, or pass an
// accepted net.Listener to ServeListener if you want to manage the socket
// yourself.
type Server struct {
	cfg      ServerConfig
	psk      []byte
	logger   *slog.Logger
	resolver *net.Resolver // nil when cfg.DNS is empty (use system resolver)

	// v6 profile (derived once from the PSK when cfg.V6 is set).
	v6prof *V6Profile
	v6perm []int
	v6mask []byte

	mode string // canonical encryption mode (see mode.go)

	listenAddrs []string // cfg.Listen split on commas and normalized
}

// buildResolver returns a net.Resolver that round-trips its DNS queries
// through the user-configured `dns = …` servers, or nil when no custom
// DNS servers are configured (in which case the system resolver is used,
// matching the historical behavior).
//
// Each upstream is an "ip[:port]" string; missing port defaults to 53.
// Servers are tried in order; the first to return a response wins.
// PreferGo: true ensures we go through this Dial hook rather than
// falling back to libc's getaddrinfo (which would silently ignore our
// custom resolver list).
func (s *Server) buildResolver() *net.Resolver {
	if len(s.cfg.DNS) == 0 {
		return nil
	}
	servers := make([]string, 0, len(s.cfg.DNS))
	for _, entry := range s.cfg.DNS {
		host := strings.TrimSpace(entry)
		if host == "" {
			continue
		}
		if _, _, err := net.SplitHostPort(host); err != nil {
			host = net.JoinHostPort(host, "53")
		}
		servers = append(servers, host)
	}
	if len(servers) == 0 {
		return nil
	}
	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			d := net.Dialer{Timeout: 5 * time.Second}
			var lastErr error
			for _, server := range servers {
				conn, err := d.DialContext(ctx, network, server)
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			if lastErr == nil {
				lastErr = errors.New("no configured DNS server is reachable")
			}
			return nil, lastErr
		},
	}
}

// normalizeListenAddr accepts the bracketless IPv6 "host:port" form that the
// official snell-server allows (e.g. `listen = ::0:2333`) and rewrites it into
// the bracketed form Go's net package requires (`[::0]:2333`). Anything that
// already parses cleanly — IPv4 `0.0.0.0:2333`, bracketed `[::]:2333`, or a
// bare `:2333` — is returned untouched, as is anything we can't confidently
// interpret (so net.Listen still surfaces a natural error).
func normalizeListenAddr(addr string) string {
	if addr == "" {
		return addr
	}
	// Already valid (IPv4 host:port, [v6]:port, or :port)? Leave it alone.
	if _, _, err := net.SplitHostPort(addr); err == nil {
		return addr
	}
	// A bracketless IPv6 address with a port has its port after the final
	// colon; everything before it must parse as an IPv6 literal.
	i := strings.LastIndex(addr, ":")
	if i <= 0 {
		return addr
	}
	host, port := addr[:i], addr[i+1:]
	if port == "" || net.ParseIP(host) == nil {
		return addr
	}
	return net.JoinHostPort(host, port)
}

// splitListenAddrs parses the `listen` value into individual addresses. Like
// the official v6 snell-server, multiple addresses may be separated by commas
// (`listen = 0.0.0.0:7177,[::]:7177`); each one is passed through
// normalizeListenAddr. Empty entries are dropped.
func splitListenAddrs(listen string) []string {
	var addrs []string
	for _, a := range strings.Split(listen, ",") {
		if a = strings.TrimSpace(a); a != "" {
			addrs = append(addrs, normalizeListenAddr(a))
		}
	}
	return addrs
}

// listenNetwork picks the network for one listen address. With a single
// address it keeps "tcp"/"udp": Go then binds a wildcard such as `0.0.0.0:p`
// dual-stack, so existing deployments keep accepting IPv6 clients on it. (The
// official server binds `0.0.0.0` IPv4-only; we deliberately keep Go's
// behavior because the bind family is not on the wire and narrowing it would
// silently drop IPv6 clients after an upgrade.) With several addresses each
// literal is pinned to its own family ("tcp4" / "tcp6", which also sets
// IPV6_V6ONLY), so the official `0.0.0.0:p,[::]:p` form binds both instead of
// colliding on the port. A bare `:p` or a hostname always keeps the base.
func listenNetwork(base, addr string, multi bool) string {
	if !multi {
		return base
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return base
	}
	ip := net.ParseIP(host)
	switch {
	case ip == nil:
		return base
	case ip.To4() != nil:
		return base + "4"
	default:
		return base + "6"
	}
}

// v6 PSK length bounds, enforced by the official v6 snell-server
// ("Parameter 'psk' length must be between 12 and 255 bytes.").
const (
	v6MinPSKLen = 12
	v6MaxPSKLen = 255
)

// defaultHandshakeReadTimeout bounds the pre-handshake phase of a connection:
// the time a client is given to complete a valid request before the server
// drops it. The official snell-server closes an idle or garbage connection
// after a comparable window ("Connection idle before handshake"); without this
// a peer could hold a goroutine open indefinitely by connecting and sending
// nothing. Overridable per-server via ServerConfig.HandshakeTimeout.
const defaultHandshakeReadTimeout = 10 * time.Second

// defaultReuseIdleTimeout bounds the idle gap between reuse sessions: the
// official v6.0.0 server closes a reuse connection idle after a completed
// session at 180 s (measured live). It is far longer than any client pool keeps
// an idle connection, so it never races a legitimate reuse.
const defaultReuseIdleTimeout = 3 * time.Minute

// Client-facing error codes, matching the compact codes the official
// snell-server v6.0.0 returns in its CommandError reply.
const (
	errCodeGeneric   byte = 1   // generic / disabled-family / unclassified
	errCodeReset     byte = 4   // upstream reset (RST), before or instead of data
	errCodeTimeout   byte = 5   // upstream connect timed out
	errCodeRefused   byte = 6   // upstream connection refused
	errCodeDNSFailed byte = 100 // upstream hostname did not resolve
	errCodeEOF       byte = 255 // upstream closed cleanly before sending a byte
	errCodeRemoteEOF byte = 101 // same, on a reuse (CONNECT v2) session
)

// classifyUpstreamError maps a dial (or early relay) error to the compact code
// and short message the official snell-server reports to the client, instead of
// leaking Go's verbose "dial tcp …: connect: …" text and the raw errno.
func classifyUpstreamError(err error) (byte, string) {
	var dnsErr *net.DNSError
	switch {
	case errors.As(err, &dnsErr):
		return errCodeDNSFailed, "DNS Failed"
	case errors.Is(err, syscall.ECONNREFUSED):
		return errCodeRefused, "connection refused"
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE):
		return errCodeReset, "connection reset by peer"
	case errors.Is(err, syscall.ETIMEDOUT), isTimeout(err):
		return errCodeTimeout, "connection timed out"
	default:
		return errCodeGeneric, "connection failed"
	}
}

func NewServer(cfg ServerConfig, logger *slog.Logger) (*Server, error) {
	if cfg.PSK == "" {
		return nil, errors.New("snell server requires psk")
	}
	if cfg.V6 && (len(cfg.PSK) < v6MinPSKLen || len(cfg.PSK) > v6MaxPSKLen) {
		return nil, fmt.Errorf("snell server: psk length must be between %d and %d bytes on v6 (got %d)", v6MinPSKLen, v6MaxPSKLen, len(cfg.PSK))
	}
	switch cfg.ObfsMode {
	case "", "off", "http", "tls":
	default:
		return nil, fmt.Errorf("snell server: unknown obfs mode %q", cfg.ObfsMode)
	}
	if cfg.HandshakeTimeout <= 0 {
		cfg.HandshakeTimeout = defaultHandshakeReadTimeout
	}
	if cfg.ReuseIdleTimeout <= 0 {
		cfg.ReuseIdleTimeout = defaultReuseIdleTimeout
	}
	if logger == nil {
		logger = slog.Default()
	}
	mode, err := NormalizeMode(cfg.Mode)
	if err != nil {
		return nil, fmt.Errorf("snell server: %w", err)
	}
	switch cfg.V6Variant {
	case "", "b1", "b2":
	default:
		return nil, fmt.Errorf("snell server: unknown v6 variant %q (use b1 or b2)", cfg.V6Variant)
	}
	// Version-specific options are silently ignored (not errors) on the other
	// wire so a single shared config still runs; the CLI logs a warning for any
	// such key it sees. `obfs` and `quic` are v5-only — the v6 wire has built-in
	// shaping and no QUIC proxy — and `mode` is v6-only.
	if cfg.V6 {
		cfg.QUIC = false
		cfg.ObfsMode = "off"
	} else {
		mode = ModeDefault
	}
	s := &Server{cfg: cfg, mode: mode, psk: []byte(cfg.PSK), logger: logger, listenAddrs: splitListenAddrs(cfg.Listen)}
	if cfg.V6 {
		// The shaped profile is only needed for the default mode; unshaped and
		// unsafe-raw carry no PSK-derived obfuscation. b2 and b3 share the wire.
		if mode == ModeDefault {
			if cfg.V6Variant == "b1" {
				s.v6prof = DeriveV6Profile(s.psk)
			} else {
				s.v6prof = DeriveV6b2Profile(s.psk)
			}
			s.v6perm = s.v6prof.Perm()
			s.v6mask = s.v6prof.Mask()
			logger.Info("snell v6 wire protocol enabled",
				"version", v6VersionLabel(cfg.V6Variant), "mode", mode,
				"R", s.v6prof.R, "rounds", s.v6prof.Rounds)
		} else {
			logger.Info("snell v6 wire protocol enabled",
				"version", v6VersionLabel(cfg.V6Variant), "mode", mode)
		}
	} else if mode != ModeDefault {
		logger.Info("snell encryption mode", "mode", mode)
	}
	if cfg.EgressInterface != "" {
		logger.Info("egress interface", "name", cfg.EgressInterface)
	}
	// Announce a restrictive outbound IP-family policy so it's visible that
	// literal targets of the disabled family will be rejected (rc2 behavior).
	if !s.allowV4() || !s.allowV6() {
		pref := normalizeIPPreference(cfg.IPPreference)
		if pref == "" {
			pref = "ipv4-only" // legacy ipv6=false
		}
		logger.Info("outbound IP-family policy", "preference", pref,
			"allow_ipv4", s.allowV4(), "allow_ipv6", s.allowV6())
	}
	if cfg.QUIC {
		logger.Info("snell quic proxy mode enabled")
	}
	if r := s.buildResolver(); r != nil {
		s.resolver = r
		for _, addr := range cfg.DNS {
			logger.Info("effective DNS", "server", addr)
		}
	}
	if cfg.TFO {
		if !tfoSupported() {
			logger.Warn("tfo requested but not supported on this platform; relying on kernel-default TFO behavior if any")
		} else {
			if ok, why := tfoListenerReady(); !ok {
				logger.Warn("tfo enabled in config but kernel listener support disabled", "reason", why)
			} else {
				logger.Info("tcp fast open enabled (listener)")
			}
			if ok, why := tfoDialerReady(); !ok {
				logger.Warn("tfo enabled in config but kernel client support disabled", "reason", why)
			} else {
				logger.Info("tcp fast open enabled (upstream dialer)")
			}
		}
	}
	return s, nil
}

// chainListenControl combines multiple Control hooks into one. Each is
// run in order; the first non-nil error stops the chain.
func chainListenControl(fns ...func(string, string, syscall.RawConn) error) func(string, string, syscall.RawConn) error {
	switch len(fns) {
	case 0:
		return nil
	case 1:
		return fns[0]
	}
	return func(network, addr string, c syscall.RawConn) error {
		for _, fn := range fns {
			if fn == nil {
				continue
			}
			if err := fn(network, addr, c); err != nil {
				return err
			}
		}
		return nil
	}
}

// dialer returns a net.Dialer configured with the server's dial timeout,
// optional egress-interface binding, optional TFO connect, and the
// custom DNS resolver when `dns = …` is set.
func (s *Server) dialer() net.Dialer {
	d := net.Dialer{Timeout: s.cfg.DialTimeout}
	if s.resolver != nil {
		d.Resolver = s.resolver
	}
	var controls []func(string, string, syscall.RawConn) error
	if s.cfg.EgressInterface != "" {
		controls = append(controls, bindEgressInterface(s.cfg.EgressInterface))
	}
	if s.cfg.TFO {
		controls = append(controls, applyTFODial)
	}
	if c := chainListenControl(controls...); c != nil {
		d.Control = c
	}
	return d
}

// listenConfig returns a net.ListenConfig with optional egress-interface
// binding and optional TFO listen.
//
// Note: egress-interface here applies to the UDP-over-TCP listener and
// the QUIC mode listener (server's outbound-facing sockets); TFO applies
// to TCP listeners only. applyTFOListen no-ops for non-tcp networks, so
// it's safe to chain it on a ListenConfig that's reused for both.
func (s *Server) listenConfig() net.ListenConfig {
	lc := net.ListenConfig{}
	var controls []func(string, string, syscall.RawConn) error
	if s.cfg.EgressInterface != "" {
		controls = append(controls, bindEgressInterface(s.cfg.EgressInterface))
	}
	if s.cfg.TFO {
		controls = append(controls, applyTFOListen)
	}
	if c := chainListenControl(controls...); c != nil {
		lc.Control = c
	}
	return lc
}

// normalizeIPPreference canonicalizes an IP-family preference string, accepting
// the official snell-server's aliases: `first-result` == default,
// `ipv4-preferred` == prefer-ipv4, `ipv6-preferred` == prefer-ipv6,
// `only-ipv4` == ipv4-only, `only-ipv6` == ipv6-only. Empty and unrecognized
// values return "" (the caller then falls back to the legacy IPv6 boolean).
func normalizeIPPreference(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "default", "first-result":
		return "default"
	case "prefer-ipv4", "ipv4-preferred":
		return "prefer-ipv4"
	case "prefer-ipv6", "ipv6-preferred":
		return "prefer-ipv6"
	case "ipv4-only", "only-ipv4":
		return "ipv4-only"
	case "ipv6-only", "only-ipv6":
		return "ipv6-only"
	default:
		return ""
	}
}

// allowV4 / allowV6 report whether outbound IPv4 / IPv6 targets are permitted
// by the configured IP-family policy. IPPreference (when set) is authoritative:
// "ipv4-only" forbids v6, "ipv6-only" forbids v4, everything else allows both.
// When IPPreference is empty we honor the legacy IPv6 boolean (false ==
// ipv4-only, true == both).
func (s *Server) allowV4() bool {
	return normalizeIPPreference(s.cfg.IPPreference) != "ipv6-only"
}

func (s *Server) allowV6() bool {
	switch normalizeIPPreference(s.cfg.IPPreference) {
	case "ipv4-only":
		return false
	case "ipv6-only", "prefer-ipv4", "prefer-ipv6", "default":
		return true
	default: // empty / unrecognized: fall back to the legacy boolean
		return s.cfg.IPv6
	}
}

// outboundNetwork returns the network family string to use for outbound dials
// of the given base ("tcp" or "udp"). When one family is disabled by the IP
// policy, it pins the network to "tcp4"/"udp4" (ipv4-only) or "tcp6"/"udp6"
// (ipv6-only) so Go's resolver and Dial only consider that family.
func (s *Server) outboundNetwork(base string) string {
	v4, v6 := s.allowV4(), s.allowV6()
	switch {
	case v4 && !v6:
		return base + "4"
	case v6 && !v4:
		return base + "6"
	default:
		return base
	}
}

// disabledLiteralError reports whether host is an IP literal whose address
// family is disabled by the server's IP-family policy. When it is, it returns
// the client-facing rejection message (matching snell-server v6.0.0rc2) and the
// family label for logging. Hostnames (non-literals) always pass through —
// their family is chosen at resolve time by outboundNetwork.
func (s *Server) disabledLiteralError(host string) (msg, family string, disabled bool) {
	ip := net.ParseIP(host)
	if ip == nil {
		return "", "", false
	}
	if ip.To4() != nil {
		if !s.allowV4() {
			return "IPv4 target is disabled by server configuration", "IPv4", true
		}
		return "", "", false
	}
	if !s.allowV6() {
		return "IPv6 target is disabled by server configuration", "IPv6", true
	}
	return "", "", false
}

// wantsFamilyOrdering reports whether the IP policy asks us to order resolved
// addresses by family — i.e. prefer-ipv4 / prefer-ipv6. The *-only preferences
// are handled by the network family string, and default lets Go's dialer decide.
func (s *Server) wantsFamilyOrdering() bool {
	p := normalizeIPPreference(s.cfg.IPPreference)
	return p == "prefer-ipv4" || p == "prefer-ipv6"
}

// orderByPreference reorders resolved addresses so the family named by
// dns-ip-preference is tried first, preserving the resolver's relative order
// within each family. Only prefer-ipv4 / prefer-ipv6 reorder; anything else is
// returned unchanged. Neither family is dropped — this is a preference, not a
// restriction (matching snell-server v6.0.0rc2).
func (s *Server) orderByPreference(addrs []netip.Addr) []netip.Addr {
	if !s.wantsFamilyOrdering() {
		return addrs
	}
	preferV6 := normalizeIPPreference(s.cfg.IPPreference) == "prefer-ipv6"
	primary := make([]netip.Addr, 0, len(addrs))
	fallback := make([]netip.Addr, 0, len(addrs))
	for _, a := range addrs {
		a = a.Unmap()
		if a.Is6() == preferV6 {
			primary = append(primary, a)
		} else {
			fallback = append(fallback, a)
		}
	}
	return append(primary, fallback...)
}

// resolver returns the DNS resolver to use: the custom one when `dns = …` is
// configured, otherwise Go's default.
func (s *Server) lookupResolver() *net.Resolver {
	if s.resolver != nil {
		return s.resolver
	}
	return net.DefaultResolver
}

// dialUpstreamTCP dials host:port for an upstream CONNECT. For prefer-ipv4 /
// prefer-ipv6 with a hostname target it resolves, tries the preferred family
// first and the other as fallback, and returns the first connection that
// succeeds. IP literals and the default / ipv4-only / ipv6-only preferences go
// straight through the dialer, whose network string already constrains the
// family and whose Happy-Eyeballs handles default ordering.
func (s *Server) dialUpstreamTCP(ctx context.Context, host string, port uint16) (net.Conn, error) {
	d := s.dialer()
	target := net.JoinHostPort(host, strconv.Itoa(int(port)))
	if !s.wantsFamilyOrdering() || net.ParseIP(host) != nil {
		return d.DialContext(ctx, s.outboundNetwork("tcp"), target)
	}
	addrs, err := s.lookupResolver().LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	ordered := s.orderByPreference(addrs)
	if len(ordered) == 0 {
		return nil, fmt.Errorf("snell: no addresses for %s", host)
	}
	var lastErr error
	for _, a := range ordered {
		conn, derr := d.DialContext(ctx, "tcp", netip.AddrPortFrom(a, port).String())
		if derr == nil {
			return conn, nil
		}
		lastErr = derr
	}
	return nil, lastErr
}

// resolveUDPTarget resolves a UDP forward target to a single address, honoring
// prefer-ipv4 / prefer-ipv6 ordering (the preferred family's first address wins,
// falling back to the other family). Default / *-only go through
// ResolveUDPAddr with the family-constrained network string.
func (s *Server) resolveUDPTarget(ctx context.Context, host string, port uint16) (*net.UDPAddr, error) {
	target := net.JoinHostPort(host, strconv.Itoa(int(port)))
	if !s.wantsFamilyOrdering() || net.ParseIP(host) != nil {
		return net.ResolveUDPAddr(s.outboundNetwork("udp"), target)
	}
	addrs, err := s.lookupResolver().LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	ordered := s.orderByPreference(addrs)
	if len(ordered) == 0 {
		return nil, fmt.Errorf("snell: no addresses for %s", host)
	}
	a := ordered[0]
	return &net.UDPAddr{IP: a.AsSlice(), Port: int(port), Zone: a.Zone()}, nil
}

// ListenAndServe binds every configured address (TCP + optionally UDP for
// QUIC proxy mode) and serves until ctx is cancelled or a listener fails
// irrecoverably. All TCP listeners are bound up front, so a bad address
// fails startup instead of leaving the server half-listening.
func (s *Server) ListenAndServe(ctx context.Context) error {
	addrs := s.listenAddrs
	if len(addrs) == 0 {
		addrs = []string{""} // net.Listen semantics: any address, random port
	}
	lc := s.listenConfig()
	lns := make([]net.Listener, 0, len(addrs))
	for _, addr := range addrs {
		ln, err := lc.Listen(ctx, listenNetwork("tcp", addr, len(addrs) > 1), addr)
		if err != nil {
			for _, l := range lns {
				_ = l.Close()
			}
			return err
		}
		lns = append(lns, ln)
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Optional QUIC proxy listener on each address (UDP). Errors from the
	// QUIC side are logged but don't take down the TCP server, so a
	// misconfigured firewall blocking UDP doesn't break TCP relay.
	if s.cfg.QUIC {
		for _, addr := range addrs {
			go func(addr string) {
				if qerr := s.ServeQUIC(ctx, listenNetwork("udp", addr, len(addrs) > 1), addr); qerr != nil {
					s.logger.Error("quic listener exited", "addr", addr, "err", qerr)
				}
			}(addr)
		}
	}

	// The first listener to fail stops the others.
	errc := make(chan error, len(lns))
	for _, ln := range lns {
		go func(ln net.Listener) { errc <- s.ServeListener(ctx, ln) }(ln)
	}
	var first error
	for range lns {
		if err := <-errc; err != nil && first == nil {
			first = err
			cancel()
		}
	}
	return first
}

// ServeListener accepts on ln until ctx is cancelled. Each connection is
// handed off to a fresh goroutine.
func (s *Server) ServeListener(ctx context.Context, ln net.Listener) error {
	s.logger.Info("snell server listening", "addr", ln.Addr().String())

	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return err
		}
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.SetKeepAlive(true)
		}
		go s.handleConn(ctx, conn)
	}
}

func (s *Server) handleConn(ctx context.Context, raw net.Conn) {
	defer raw.Close()

	conn, err := obfs.NewObfsServer(raw, s.cfg.ObfsMode)
	if err != nil {
		s.logger.Warn("obfs server init failed", "err", err)
		return
	}

	// Bound the pre-handshake phase. The deadline is cleared once the first
	// request has been parsed (in handleTCP / handleUDP / the ping branch), so
	// it never interferes with an established tunnel or reuse relay.
	_ = conn.SetReadDeadline(time.Now().Add(s.cfg.HandshakeTimeout))
	var stream *Snell
	switch s.mode {
	case ModeUnshaped:
		stream = ServerStreamConnUnshaped(conn, s.psk)
	case ModeUnsafeRaw:
		stream = ServerStreamConnRaw(conn, s.psk)
	default: // ModeDefault
		if s.v6prof != nil { // v6 (b1) or v6b2
			stream = ServerStreamConnV6(conn, s.psk, s.v6prof, s.v6perm, s.v6mask)
		} else {
			stream = ServerStreamConn(conn, s.psk)
		}
	}

	for {
		reuse, err := s.handleRequest(ctx, stream)
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, ErrZeroChunk) {
				s.logger.Debug("snell request ended", "remote", raw.RemoteAddr().String(), "err", err)
			}
			return
		}
		if !reuse {
			return
		}
		// Between reuse sessions the connection is idle until the client sends
		// its next request. Bound that wait too, so an authenticated client
		// cannot park a connection forever after one request. The deadline is
		// cleared again once the next request is parsed. It must stay longer
		// than a client's pool idle age (opensnell's pool keeps a conn 15 s).
		_ = conn.SetReadDeadline(time.Now().Add(s.cfg.ReuseIdleTimeout))
	}
}

func (s *Server) handleRequest(ctx context.Context, stream *Snell) (bool, error) {
	br := bufio.NewReader(stream)

	version, err := br.ReadByte()
	if err != nil {
		return false, err
	}
	if version != HeaderVersion {
		return false, fmt.Errorf("snell: invalid protocol version 0x%x", version)
	}

	command, err := br.ReadByte()
	if err != nil {
		return false, err
	}
	if command == CommandPing {
		_ = stream.Conn.SetReadDeadline(time.Time{})
		if _, err := stream.Write([]byte{ResponsePong}); err != nil {
			return false, err
		}
		return false, nil
	}

	if _, err := readClientID(br); err != nil {
		return false, err
	}

	switch command {
	case CommandConnect, CommandConnectV2:
		return s.handleTCP(ctx, stream, br, command == CommandConnectV2)
	case CommandUDP:
		if !s.cfg.UDP {
			return false, writeServerError(stream, 1, "UDP disabled")
		}
		return false, s.handleUDP(ctx, stream)
	default:
		return false, fmt.Errorf("snell: unknown command 0x%x", command)
	}
}

func readClientID(r *bufio.Reader) (string, error) {
	length, err := r.ReadByte()
	if err != nil {
		return "", err
	}
	if length == 0 {
		return "", nil
	}
	id := make([]byte, int(length))
	if _, err := io.ReadFull(r, id); err != nil {
		return "", err
	}
	return string(id), nil
}

func (s *Server) handleTCP(ctx context.Context, stream *Snell, br *bufio.Reader, reuse bool) (bool, error) {
	hostLen, err := br.ReadByte()
	if err != nil {
		return false, err
	}
	if hostLen == 0 {
		return false, errors.New("snell connect host is empty")
	}
	hostBytes := make([]byte, int(hostLen))
	if _, err := io.ReadFull(br, hostBytes); err != nil {
		return false, err
	}
	var portBytes [2]byte
	if _, err := io.ReadFull(br, portBytes[:]); err != nil {
		return false, err
	}
	host := string(hostBytes)
	port := binary.BigEndian.Uint16(portBytes[:])
	target := net.JoinHostPort(host, strconv.Itoa(int(port)))

	// Request fully parsed: the pre-handshake deadline has served its purpose.
	// Clear it so the relay (which manages its own deadlines) runs unbounded.
	_ = stream.Conn.SetReadDeadline(time.Time{})

	s.logger.Info("snell tcp",
		"remote", stream.Conn.RemoteAddr().String(),
		"target", target,
		"reuse", reuse,
	)

	// Reject IP-literal targets whose address family is disabled by the
	// server's dns-ip-preference, with a clear message (snell-server v6.0.0rc2).
	// A hostname target is left for the resolver + outboundNetwork to steer.
	if msg, family, disabled := s.disabledLiteralError(host); disabled {
		s.logger.Warn("target rejected: IP family disabled by server configuration",
			"target", target, "family", family)
		if werr := writeServerError(stream, errCodeGeneric, msg); werr != nil {
			return false, werr
		}
		return reuse, nil
	}

	upstream, derr := s.dialUpstreamTCP(ctx, host, port)
	if derr != nil {
		// Report the official server's compact code and short message; log the
		// full Go error (with the target) for the operator.
		code, msg := classifyUpstreamError(derr)
		s.logger.Warn("upstream dial failed", "target", target, "code", code, "err", derr)
		if werr := writeServerError(stream, code, msg); werr != nil {
			return false, werr
		}
		return reuse, nil
	}
	defer upstream.Close()
	if tc, ok := upstream.(*net.TCPConn); ok {
		_ = tc.SetKeepAlive(true)
	}

	// Lazy CONNECT response: instead of immediately writing the single
	// ResponseTunnel byte as its own frame, defer it until the first
	// real upstream→client data and merge them into one frame. Matches
	// Surge v5 server's Dynamic Record Sizing optimization (smaller and
	// more "natural-looking" first frame on the wire).
	lazy := &lazyResponseStream{Conn: stream}

	// Wrap the stream so the relay sees client's zero-chunk half-close as
	// io.EOF (instead of an error). This lets utils.Relay terminate
	// gracefully when the client sends its zero chunk.
	left := &serverReadConn{Conn: lazy, br: br}
	respErr := utils.RelayHalfClose(left, upstream)

	// If the relay ended without the server ever writing anything, the
	// upstream accepted the connection and then closed or reset it before
	// sending a single byte. The client is still waiting for its status byte.
	// The official snell-server reports this as an error rather than as an
	// established-then-empty tunnel: code 255 "end of file" for a clean close
	// (101 "Remote EOF" on a reuse session), code 4 "connection reset by peer"
	// for an RST (all measured live). Do the
	// same and drop the connection: the session never produced a tunnel, so
	// there is nothing to reuse.
	if !lazy.sent.Load() {
		code, msg := errCodeEOF, "end of file"
		if reuse {
			code, msg = errCodeRemoteEOF, "Remote EOF"
		}
		if respErr != nil {
			code, msg = classifyUpstreamError(respErr)
		}
		s.logger.Warn("upstream closed before sending data", "target", target, "code", code, "err", respErr)
		_ = stream.Conn.SetReadDeadline(time.Time{})
		_ = writeServerError(stream, code, msg)
		return false, nil
	}

	if !reuse {
		return false, nil
	}

	// reuse-mode cleanup. Reset any deadline set by Relay so we can talk
	// to the client one more time, then send our zero chunk and ensure
	// the client's zero chunk has been drained.
	_ = stream.Conn.SetReadDeadline(time.Time{})
	if _, err := lazy.Write(nil); err != nil {
		return false, nil
	}
	if !left.zeroChunkSeen {
		// Upstream closed before the client; drain until we see the
		// client's zero chunk so the next request starts on a clean
		// frame boundary. Deliberately no deadline: the official server
		// keeps this phase open too (still open after 1800 s, measured
		// live). Only a PSK holder can park a connection here, and the
		// listener's TCP keepalive still reaps peers that vanish.
		drain := pool.Get(pool.RelayBufferSize)
		defer func() { _ = pool.Put(drain) }()
		for {
			_, err := left.Read(drain)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return false, nil
			}
		}
	}
	return true, nil
}

// lazyResponseStream wraps the snell stream so the first non-error
// response byte (ResponseTunnel) is merged with the first frame of
// upstream→client relay data, instead of being sent as its own frame.
//
// Behavior on Write:
//   - First call with len(p) > 0: send AEAD(ResponseTunnel || p) in one
//     frame, return n=len(p) on success.
//   - First call with len(p) == 0: send ResponseTunnel as its own frame,
//     then forward the zero-chunk (half-close) frame.
//   - Subsequent calls: pass through unchanged.
//
// The status flag uses atomic.Bool because Write is called from the
// relay's goroutine and the caller may inspect `sent` from another
// goroutine to decide whether to emit a fallback at end-of-session.
type lazyResponseStream struct {
	net.Conn
	mu   sync.Mutex
	sent atomic.Bool
}

func (l *lazyResponseStream) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.sent.Load() {
		return l.Conn.Write(p)
	}
	l.sent.Store(true)

	if len(p) == 0 {
		// No upstream data ever flowed. Emit ResponseTunnel by itself,
		// then forward the requested zero chunk so the client sees a
		// proper half-close after the tunnel-established signal.
		if _, err := l.Conn.Write([]byte{ResponseTunnel}); err != nil {
			return 0, err
		}
		return l.Conn.Write(p)
	}

	merged := make([]byte, 1+len(p))
	merged[0] = ResponseTunnel
	copy(merged[1:], p)
	n, err := l.Conn.Write(merged)
	if err != nil {
		return 0, err
	}
	// The caller asked us to write len(p) bytes; we wrote 1+len(p).
	// Report back len(p) on success so io.Copy accounting stays sane.
	if n < len(merged) {
		// Partial write — translate proportionally, but the snell
		// frame writer always writes whole frames, so this branch is
		// effectively unreachable in practice.
		return 0, io.ErrShortWrite
	}
	return len(p), nil
}

// serverReadConn wraps a *Snell + bufio.Reader so that:
//   - reads continue to flow through the bufio.Reader (preserving any
//     bytes it has already absorbed from the stream), and
//   - the snell zero-chunk half-close is surfaced to the relay as
//     io.EOF instead of ErrZeroChunk, allowing io.Copy to terminate
//     cleanly.
type serverReadConn struct {
	net.Conn
	br            *bufio.Reader
	zeroChunkSeen bool
}

func (b *serverReadConn) Read(p []byte) (int, error) {
	n, err := b.br.Read(p)
	if errors.Is(err, ErrZeroChunk) {
		b.zeroChunkSeen = true
		err = io.EOF
	}
	return n, err
}

func (s *Server) handleUDP(ctx context.Context, stream *Snell) error {
	// Request parsed: clear the pre-handshake deadline before the relay loop,
	// whose own reads are driven by the client's datagram cadence.
	_ = stream.Conn.SetReadDeadline(time.Time{})
	s.logger.Info("snell udp session start", "remote", stream.Conn.RemoteAddr().String())
	if _, err := stream.Write([]byte{ResponseTunnel}); err != nil {
		return err
	}

	lc := s.listenConfig()
	pc, err := lc.ListenPacket(ctx, s.outboundNetwork("udp"), ":0")
	if err != nil {
		return writeServerError(stream, errnoOf(err), err.Error())
	}
	defer pc.Close()

	writeMu := &sync.Mutex{}
	ingressDone := make(chan struct{})
	go s.handleUDPIngress(stream, pc, writeMu, ingressDone)

	buf := pool.Get(MaxPayloadLength)
	defer func() { _ = pool.Put(buf) }()

	cache := newAddrCache(256)

	for {
		n, rerr := stream.Read(buf)
		if rerr != nil {
			if errors.Is(rerr, io.EOF) || errors.Is(rerr, ErrZeroChunk) {
				rerr = nil
			}
			_ = pc.Close()
			<-ingressDone
			return rerr
		}
		req, perr := ParseUDPRequest(buf[:n])
		if perr != nil {
			_ = pc.Close()
			<-ingressDone
			return perr
		}

		var target, host string
		if req.IP.IsValid() {
			host = req.IP.String()
		} else {
			host = req.Host
		}
		target = net.JoinHostPort(host, strconv.Itoa(int(req.Port)))

		// Drop IP-literal datagrams whose address family is disabled by the
		// server's dns-ip-preference (snell-server v6.0.0rc2). UDP has no
		// per-datagram error channel, so we log and skip rather than reply.
		if _, family, disabled := s.disabledLiteralError(host); disabled {
			s.logger.Warn("udp target rejected: IP family disabled by server configuration",
				"target", target, "family", family)
			continue
		}

		uaddr, ok := cache.get(target)
		if !ok {
			resolved, rerr := s.resolveUDPTarget(ctx, host, req.Port)
			if rerr != nil {
				s.logger.Warn("udp resolve failed", "target", target, "err", rerr)
				continue
			}
			cache.put(target, resolved)
			uaddr = resolved
		}

		s.logger.Debug("snell udp forward", "target", target, "payload", len(req.Payload))
		if _, werr := pc.WriteTo(req.Payload, uaddr); werr != nil {
			s.logger.Warn("udp write to remote failed", "target", target, "err", werr)
			break
		}
	}
	_ = pc.Close()
	<-ingressDone
	return nil
}

func (s *Server) handleUDPIngress(stream *Snell, pc net.PacketConn, writeMu *sync.Mutex, done chan<- struct{}) {
	defer close(done)
	buf := pool.Get(MaxPayloadLength)
	defer func() { _ = pool.Put(buf) }()

	for {
		n, raddr, err := pc.ReadFrom(buf)
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				s.logger.Debug("udp ingress error", "err", err)
			}
			return
		}
		s.logger.Debug("snell udp ingress", "from", raddr.String(), "len", n)
		writeMu.Lock()
		_, werr := WritePacketResponse(stream, raddr, buf[:n])
		writeMu.Unlock()
		if werr != nil {
			s.logger.Debug("udp response write failed", "err", werr)
			return
		}
	}
}

func writeServerError(w io.Writer, code byte, msg string) error {
	if len(msg) > 250 {
		msg = msg[:250]
	}
	buf := make([]byte, 0, 3+len(msg))
	buf = append(buf, ResponseError, code, byte(len(msg)))
	buf = append(buf, msg...)
	_, err := w.Write(buf)
	return err
}

func errnoOf(err error) byte {
	var sce syscall.Errno
	if errors.As(err, &sce) {
		return byte(sce)
	}
	return 0
}

// addrCache is a tiny LRU-ish cache. We do not need real LRU semantics for
// per-connection UDP destination resolution.
type addrCache struct {
	max   int
	mu    sync.Mutex
	store map[string]*net.UDPAddr
}

func newAddrCache(max int) *addrCache {
	return &addrCache{max: max, store: make(map[string]*net.UDPAddr, max)}
}

func (c *addrCache) get(k string) (*net.UDPAddr, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.store[k]
	return v, ok
}

func (c *addrCache) put(k string, v *net.UDPAddr) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.store) >= c.max {
		for evict := range c.store {
			delete(c.store, evict)
			if len(c.store) < c.max {
				break
			}
		}
	}
	c.store[k] = v
}
