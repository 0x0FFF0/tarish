/*
 * This file is part of opensnell.
 * SPDX-License-Identifier: GPL-3.0-or-later
 */

package snell

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/missuo/opensnell/components/obfs"
	"github.com/missuo/opensnell/components/socks5"
	"github.com/missuo/opensnell/components/utils"
	"github.com/missuo/opensnell/components/utils/pool"
)

// ClientConfig configures a client-side snell dialer.
type ClientConfig struct {
	Server      string // host:port of remote snell server
	PSK         string
	ObfsMode    string
	ObfsHost    string // SNI/Host header for http/tls obfs
	Reuse       bool
	DialTimeout time.Duration

	// Version selects the protocol variant the client logs/announces. It
	// is "v4" or "v5"; default is "v5". Empty maps to "v5".
	//
	// Today this is informational only — v4 and v5 share the same TCP
	// wire format (same AES-128-GCM + Argon2id KDF, same frame layout)
	// and the v5 server's documented backward compatibility means a v4
	// client connects to a v5 server transparently. The field is wired
	// up now so a future QUIC-mode implementation can switch on it
	// without breaking config compatibility.
	Version string

	// Mode selects the Snell v6.0.0b3 encryption mode and MUST match the
	// server: "default" (obfuscation + AES), "unshaped" (AES only), or
	// "unsafe-raw" (cleartext). Empty maps to "default". See mode.go.
	Mode string

	// TFO enables TCP Fast Open (RFC 7413) on outbound dials to the
	// snell server. When the kernel cooperates, the snell CONNECT
	// header rides along in the SYN packet, eliminating one round-trip
	// per fresh upstream TCP. Matches Surge's per-proxy `tfo = true`.
	//
	// Linux only (uses TCP_FASTOPEN_CONNECT setsockopt). On other
	// platforms the option is silently no-op. Off by default.
	TFO bool

	// SocksUser / SocksPass gate the local SOCKS5 listener with RFC 1929
	// username/password authentication. When both are empty the listener
	// offers "no authentication required" (the historical behaviour); when
	// set, clients must authenticate. This protects a listener that is bound
	// to a non-loopback address or reached through a NAT port-forward.
	SocksUser string
	SocksPass string
}

// normalizedVersion collapses the accepted version spellings to the wire the
// client speaks. All v6 selectors map to a single "v6" — the binary always runs
// the latest v6 wire (b2/b3/b4/rc/rc2/v6.0.0 default, which are byte-identical). The
// older b1 / explicit-b2 selectors are no longer distinct wires here (see
// deprecatedV6Pin); their derivation code is retained in the package for
// reference and tests.
func (c ClientConfig) normalizedVersion() string {
	switch strings.ToLower(strings.TrimSpace(c.Version)) {
	case "", "v5", "5":
		return "v5"
	case "v4", "4":
		return "v4"
	case "v6", "6", "v6.0.0", "6.0.0",
		"v6b1", "v6.0.0b1", "6b1",
		"v6b2", "v6.0.0b2", "6b2",
		"v6b3", "v6.0.0b3", "6b3",
		"v6b4", "v6.0.0b4", "6b4",
		"v6rc", "v6.0.0rc", "6rc",
		"v6rc2", "v6.0.0rc2", "6rc2":
		return "v6"
	default:
		return strings.ToLower(strings.TrimSpace(c.Version))
	}
}

// deprecatedV6Pin reports whether the raw version explicitly pins an old v6 beta
// (b1 or b2). Those are no longer selectable — the client runs the latest wire
// (b3) regardless — so the caller logs a deprecation warning.
func (c ClientConfig) deprecatedV6Pin() bool {
	switch strings.ToLower(strings.TrimSpace(c.Version)) {
	case "v6b1", "v6.0.0b1", "6b1", "v6b2", "v6.0.0b2", "6b2":
		return true
	default:
		return false
	}
}

// Client dials snell servers and exposes a local SOCKS5 entry point.
type Client struct {
	cfg    ClientConfig
	mode   string // canonical encryption mode (see mode.go)
	psk    []byte
	host   string
	port   string
	pool   *Pool
	logger *slog.Logger

	// socksAuth gates the local SOCKS5 listener. nil means no authentication
	// (the listener offers method 0); non-nil requires RFC 1929 user/pass.
	socksAuth socks5.Authenticator

	// v6 profile (derived once from the PSK when version is v6).
	v6prof *V6Profile
	v6perm []int
	v6mask []byte
}

func NewClient(cfg ClientConfig, logger *slog.Logger) (*Client, error) {
	if cfg.Server == "" {
		return nil, errors.New("snell client requires server")
	}
	if cfg.PSK == "" {
		return nil, errors.New("snell client requires psk")
	}
	switch cfg.ObfsMode {
	case "", "off", "http", "tls":
	default:
		return nil, fmt.Errorf("snell client: unknown obfs mode %q", cfg.ObfsMode)
	}
	switch cfg.normalizedVersion() {
	case "v4", "v5", "v6":
	default:
		return nil, fmt.Errorf("snell client: unsupported version %q (use v4, v5, or v6)", cfg.Version)
	}
	mode, err := NormalizeMode(cfg.Mode)
	if err != nil {
		return nil, fmt.Errorf("snell client: %w", err)
	}
	host, port, err := net.SplitHostPort(cfg.Server)
	if err != nil {
		return nil, fmt.Errorf("snell client: invalid server %q: %w", cfg.Server, err)
	}
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = 8 * time.Second
	}
	if cfg.ObfsHost == "" {
		cfg.ObfsHost = host
	}
	if logger == nil {
		logger = slog.Default()
	}
	if cfg.TFO {
		if !tfoSupported() {
			logger.Warn("tfo requested but not supported on this platform; relying on kernel-default TFO behavior if any")
		} else if ok, why := tfoDialerReady(); !ok {
			logger.Warn("tfo enabled in config but kernel client support disabled", "reason", why)
		} else {
			logger.Info("tcp fast open enabled (outbound dialer)")
		}
	}
	// Version-specific options are ignored (not errors) on the other wire so a
	// shared config still runs. obfs is v5-only (v6 has built-in shaping); mode
	// is v6-only.
	isV6 := cfg.normalizedVersion() == "v6"
	if isV6 {
		if cfg.deprecatedV6Pin() {
			logger.Warn("explicit v6 beta selectors (v6b1 / v6b2) are deprecated and no longer selectable; running the latest v6 wire", "version", cfg.Version, "using", v6VersionLabel(""))
		}
		if o := strings.ToLower(strings.TrimSpace(cfg.ObfsMode)); o != "" && o != "off" {
			logger.Warn("`obfs` is a v5-only option and is ignored on v6 (v6 has built-in obfuscation); running with obfs disabled", "obfs", cfg.ObfsMode)
		}
		cfg.ObfsMode = "off"
	} else if mode != ModeDefault {
		logger.Warn("`mode` is a v6-only option and is ignored on v5; running the default v5 AEAD wire", "mode", cfg.Mode)
		mode = ModeDefault
	}

	// Display version: the v6 wire reports the latest user-facing release (v6.0.0).
	displayVersion := cfg.normalizedVersion()
	if isV6 {
		displayVersion = v6VersionLabel("")
	}
	logger.Info("snell client",
		"server", cfg.Server,
		"version", displayVersion,
		"mode", mode,
		"reuse", cfg.Reuse,
		"obfs", cfg.ObfsMode,
	)

	// SOCKS5 username/password auth (RFC 1929). Requiring one without the
	// other is almost always a config mistake, so reject it rather than
	// silently accepting an empty username or password.
	var socksAuth socks5.Authenticator
	if cfg.SocksUser != "" || cfg.SocksPass != "" {
		if cfg.SocksUser == "" || cfg.SocksPass == "" {
			return nil, errors.New("snell client: SOCKS5 auth requires both username and password")
		}
		socksAuth = socks5.UserPass{Username: cfg.SocksUser, Password: cfg.SocksPass}
		logger.Info("SOCKS5 username/password authentication enabled", "username", cfg.SocksUser)
	} else {
		logger.Warn("SOCKS5 listener has no authentication; bind to 127.0.0.1 or set username/password before exposing it")
	}

	c := &Client{cfg: cfg, mode: mode, psk: []byte(cfg.PSK), host: host, port: port, logger: logger, socksAuth: socksAuth}
	// The shaped v6 profile is only needed for the default mode; unshaped and
	// unsafe-raw carry no PSK-derived obfuscation, so we skip the derivation.
	// The binary runs only the latest v6 wire (b2/b3/b4/rc/rc2/v6.0.0 default all share
	// the b2 profile).
	if mode == ModeDefault && cfg.normalizedVersion() == "v6" {
		c.v6prof = DeriveV6b2Profile(c.psk)
	}
	if c.v6prof != nil {
		c.v6perm = c.v6prof.Perm()
		c.v6mask = c.v6prof.Mask()
		logger.Info("snell v6 wire protocol enabled",
			"version", displayVersion, "mode", mode, "R", c.v6prof.R, "rounds", c.v6prof.Rounds)
	}
	if cfg.Reuse {
		c.pool = NewPool(c.dialFresh)
		if c.v6prof != nil {
			// The two-session cap mirrors the v5.0.1 server, which closes a
			// reuse connection after its second session. The v6.0.0 server
			// keeps serving sessions on one connection (5/5 measured live,
			// frame index and chunk ramp continuing), so v6 is uncapped.
			c.pool.maxUsesPerConn = 0
		}
	}
	return c, nil
}

// dialFresh opens a new TCP+obfs+snell connection to the server, with no
// CONNECT header written yet.
func (c *Client) dialFresh(ctx context.Context) (*Snell, error) {
	dialer := net.Dialer{Timeout: c.cfg.DialTimeout}
	if c.cfg.TFO {
		dialer.Control = applyTFODial
	}
	raw, err := dialer.DialContext(ctx, "tcp", c.cfg.Server)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = raw.Close()
		return nil, err
	}
	if tc, ok := raw.(*net.TCPConn); ok {
		_ = tc.SetKeepAlive(true)
	}
	obfsConn, err := obfs.NewObfsClient(raw, c.cfg.ObfsHost, c.port, c.cfg.ObfsMode)
	if err != nil {
		_ = raw.Close()
		return nil, err
	}
	switch c.mode {
	case ModeUnshaped:
		return StreamConnUnshaped(obfsConn, c.psk), nil
	case ModeUnsafeRaw:
		return StreamConnRaw(obfsConn, c.psk), nil
	}
	if c.v6prof != nil {
		return StreamConnV6(obfsConn, c.psk, c.v6prof, c.v6perm, c.v6mask), nil
	}
	return StreamConn(obfsConn, c.psk), nil
}

// DialTCP opens a snell TCP connection to (host, port).
//
// Reuse-aware: tries the pool first; if the pool yields a connection but
// writing the request header fails (server already closed the TCP socket
// between sessions, broken pipe), the stale conn is discarded and a fresh
// one is dialed. The caller never sees the pool's bookkeeping.
//
// We can't retry transparently *after* the conn is exposed to a relay,
// because by then bytes from the local side (e.g., a TLS ClientHello) may
// have already been pushed to a now-dead socket. So the only safe retry
// point is before WriteHeader returns. The first-read EOF case is handled
// instead by the per-connection use cap in the pool (see Pool.Get).
func (c *Client) DialTCP(ctx context.Context, host string, port uint16) (net.Conn, error) {
	if len(host) > 255 {
		return nil, errors.New("snell client: host name too long")
	}

	if c.pool != nil {
		for attempts := 0; attempts < 2; attempts++ {
			conn, perr := c.pool.GetContext(ctx)
			if perr != nil {
				break
			}
			if werr := c.writeEstablishmentHeader(ctx, conn, host, port, true); werr != nil {
				c.logger.Debug("pool conn write failed, retry", "attempt", attempts, "err", werr)
				continue
			}
			return conn, nil
		}
	}

	conn, err := c.dialFresh(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.writeEstablishmentHeader(ctx, conn, host, port, c.cfg.Reuse); err != nil {
		return nil, err
	}
	return conn, nil
}

// writeEstablishmentHeader bounds the CONNECT/obfs first write with a socket
// deadline and closes the conn if ctx is cancelled. On success it clears the
// establishment deadline and stops the cancel watcher so the returned
// connection is not tied to the dial context.
func (c *Client) writeEstablishmentHeader(ctx context.Context, conn net.Conn, host string, port uint16, reuse bool) error {
	if conn == nil {
		return errors.New("snell client: nil establishment conn")
	}
	if err := ctx.Err(); err != nil {
		_ = conn.Close()
		return err
	}

	fallback := c.cfg.DialTimeout
	if fallback <= 0 {
		fallback = 8 * time.Second
	}
	deadline := time.Now().Add(fallback)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)

	stop := watchEstablishmentCancel(ctx, conn)
	err := WriteHeader(conn, host, port, reuse)
	stop()

	if err != nil {
		_ = conn.Close()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	if err := ctx.Err(); err != nil {
		_ = conn.Close()
		return err
	}
	_ = conn.SetDeadline(time.Time{})
	return nil
}

func watchEstablishmentCancel(ctx context.Context, conn net.Conn) func() bool {
	return context.AfterFunc(ctx, func() { _ = conn.Close() })
}

// DialUDP opens a snell UDP-associate connection. Returns a net.PacketConn
// the caller can use to ferry datagrams. The returned PacketConn must be
// closed by the caller.
func (c *Client) DialUDP(ctx context.Context) (net.PacketConn, error) {
	conn, err := c.dialFresh(ctx)
	if err != nil {
		return nil, err
	}
	if err := WriteUDPHeader(conn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	// Drain server's ResponseTunnel byte before exposing packetConn.
	if err := conn.ReadReply(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return PacketConn(conn), nil
}

// ServeSOCKS5 listens on listenAddr and forwards SOCKS5 CONNECT and
// UDP-ASSOCIATE requests through the snell server.
func (c *Client) ServeSOCKS5(ctx context.Context, listenAddr string) error {
	lc := net.ListenConfig{}
	ln, err := lc.Listen(ctx, "tcp", listenAddr)
	if err != nil {
		return err
	}
	c.logger.Info("SOCKS5 proxy listening", "addr", ln.Addr().String())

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
		go c.handleSocks(ctx, conn)
	}
}

func (c *Client) handleSocks(ctx context.Context, conn net.Conn) {
	defer conn.Close()

	addr, cmd, err := socks5.ServerHandshake(conn, c.socksAuth)
	if err != nil {
		c.logger.Debug("SOCKS handshake failed", "remote", conn.RemoteAddr().String(), "err", err)
		return
	}

	switch cmd {
	case socks5.CmdConnect:
		c.handleSocksConnect(ctx, conn, addr)
	case socks5.CmdUDPAssociate:
		c.handleSocksUDP(ctx, conn, addr)
	default:
		c.logger.Debug("SOCKS command not supported", "cmd", cmd)
	}
}

func (c *Client) handleSocksConnect(ctx context.Context, conn net.Conn, addr socks5.Addr) {
	host, port := addr.HostPort()
	c.logger.Info("snell tcp",
		"remote", conn.RemoteAddr().String(),
		"target", net.JoinHostPort(host, strconv.Itoa(int(port))),
	)

	upstream, err := c.DialTCP(ctx, host, port)
	if err != nil {
		c.logger.Warn("snell dial failed", "target", addr.String(), "err", err)
		return
	}
	defer upstream.Close()

	utils.Relay(conn, upstream)
}

// handleSocksUDP wires a SOCKS5 UDP relay socket through to the snell
// server. Per RFC 1928, the SOCKS5 TCP control channel staying open is
// what authorizes the UDP relay — so we keep the TCP conn open and tear
// the whole thing down when it closes.
func (c *Client) handleSocksUDP(ctx context.Context, ctrl net.Conn, _ socks5.Addr) {
	// Bind the UDP relay to the address the client reached us on, not to every
	// interface: a SOCKS5 listener on 127.0.0.1 must not expose an open UDP
	// relay on the public interfaces.
	var bindIP net.IP
	var bindZone string
	if la, ok := ctrl.LocalAddr().(*net.TCPAddr); ok {
		bindIP, bindZone = la.IP, la.Zone
	}
	// Only the client that owns this association may use the relay. RFC 1928
	// leaves UDP datagrams unauthenticated, so with username/password auth on,
	// an unrestricted relay would let anyone who finds the port send through
	// the tunnel and steal the replies.
	var clientIP net.IP
	if ra, ok := ctrl.RemoteAddr().(*net.TCPAddr); ok {
		clientIP = ra.IP
	}
	udpLn, err := net.ListenUDP("udp", &net.UDPAddr{IP: bindIP, Zone: bindZone})
	if err != nil {
		c.logger.Warn("local UDP listen failed", "err", err)
		return
	}
	defer udpLn.Close()

	// Reply to the UDP ASSOCIATE with the *actual* relay address: the host the
	// client reached us on (the TCP control socket's local IP) plus the UDP
	// relay socket's bound port. ServerHandshake deferred this reply precisely
	// because the relay port isn't known until ListenPacket above. Reporting
	// the TCP port here (the previous behavior) made standard SOCKS5 UDP
	// clients send datagrams to a port with no UDP listener.
	relayHost, _, _ := net.SplitHostPort(ctrl.LocalAddr().String())
	_, relayPortStr, _ := net.SplitHostPort(udpLn.LocalAddr().String())
	relayPort, _ := strconv.Atoi(relayPortStr)
	if err := socks5.WriteReply(ctrl, &net.UDPAddr{IP: net.ParseIP(relayHost), Port: relayPort}); err != nil {
		c.logger.Warn("udp associate reply failed", "err", err)
		return
	}

	snellPC, err := c.DialUDP(ctx)
	if err != nil {
		c.logger.Warn("snell udp dial failed", "err", err)
		return
	}
	defer snellPC.Close()

	// Cache the first source address from the SOCKS5 client so we know
	// where to send replies. (Multiple sources from the same TCP control
	// connection are unusual but supported.)
	var clientAddrMu sync.Mutex
	var clientAddr net.Addr

	ctx2, cancel := context.WithCancel(ctx)
	defer cancel()

	// Pump 1: SOCKS5 client -> snell server
	go func() {
		defer cancel()
		buf := pool.Get(pool.RelayBufferSize)
		defer func() { _ = pool.Put(buf) }()
		for {
			if err := udpLn.SetReadDeadline(time.Now().Add(5 * time.Minute)); err != nil {
				return
			}
			n, src, err := udpLn.ReadFrom(buf)
			if err != nil {
				return
			}
			// Drop datagrams that don't come from the client that opened this
			// association, and once a source is accepted, keep replying to
			// that one source only, so a third party can't redirect replies.
			usrc, ok := src.(*net.UDPAddr)
			if !ok || (clientIP != nil && !usrc.IP.Equal(clientIP)) {
				continue
			}
			clientAddrMu.Lock()
			if clientAddr == nil {
				clientAddr = usrc
			} else if ca := clientAddr.(*net.UDPAddr); !ca.IP.Equal(usrc.IP) || ca.Port != usrc.Port {
				clientAddrMu.Unlock()
				continue
			}
			clientAddrMu.Unlock()

			addr, payload, err := socks5.DecodeUDPPacket(buf[:n])
			if err != nil {
				continue
			}

			ua := addr.UDPAddr()
			if ua == nil {
				// snell wire format also accepts domain names — we punt
				// these by resolving locally. The server resolves
				// AtypDomainName itself, but the snell client packet
				// helpers don't currently have a domain-aware path; resolve
				// here for simplicity.
				ua, err = net.ResolveUDPAddr("udp", addr.String())
				if err != nil {
					continue
				}
			}
			if _, err := snellPC.WriteTo(payload, ua); err != nil {
				return
			}
		}
	}()

	// Pump 2: snell server -> SOCKS5 client
	go func() {
		defer cancel()
		buf := pool.Get(pool.RelayBufferSize)
		defer func() { _ = pool.Put(buf) }()
		for {
			n, raddr, err := snellPC.ReadFrom(buf)
			if err != nil {
				return
			}
			clientAddrMu.Lock()
			dst := clientAddr
			clientAddrMu.Unlock()
			if dst == nil {
				continue
			}
			socksAddr := socks5.ParseAddrToSocksAddr(raddr)
			frame, err := socks5.EncodeUDPPacket(socksAddr, buf[:n])
			if err != nil {
				continue
			}
			if _, err := udpLn.WriteTo(frame, dst); err != nil {
				return
			}
		}
	}()

	// Pump 3: TCP control channel — when client closes, tear down.
	go func() {
		defer cancel()
		discard := pool.Get(pool.RelayBufferSize)
		defer func() { _ = pool.Put(discard) }()
		for {
			_, err := ctrl.Read(discard)
			if err != nil {
				return
			}
		}
	}()

	<-ctx2.Done()
}
