package agent

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"tarish/config"
	"tarish/proxy"
)

var (
	errSnellUnavailable = errors.New("no Snell route to agent")
	agentTransport      = &serverTransport{}
)

type serverTransport struct {
	mu        sync.Mutex
	host      string
	nodes     []proxy.NodeSpec
	transport *http.Transport
	lastRoute string
}

func serverHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:   timeout,
		Transport: agentTransport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			// These requests carry Cloudflare Access headers.
			return http.ErrUseLastResponse
		},
	}
}

func (s *serverTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" || !config.IsServerProxyEnabled() {
		return http.DefaultTransport.RoundTrip(req)
	}

	nodes := agentNodes()
	if len(nodes) > 0 {
		transport := s.snellTransport(req.URL.Host, nodes)
		resp, err := transport.RoundTrip(req)
		if !errors.Is(err, errSnellUnavailable) || req.Context().Err() != nil {
			return resp, err
		}
		if req.Body != nil && req.Body != http.NoBody {
			if req.GetBody == nil {
				return nil, err
			}
			body, bodyErr := req.GetBody()
			if bodyErr != nil {
				return nil, bodyErr
			}
			req = req.Clone(req.Context())
			req.Body = body
		}
	}

	// A failed dial happens before HTTP can write headers or a body.
	// Only that failure permits a direct retry of reports and ACKs.
	s.logRoute("direct fallback")
	return http.DefaultTransport.RoundTrip(req)
}

func agentNodes() []proxy.NodeSpec {
	store, err := proxy.OpenStore()
	if err != nil {
		return nil
	}
	snap, _, expired, _ := store.ActiveSnapshot(time.Now())
	if expired || snap == nil {
		return nil
	}
	// The seed stays eligible after operator-supplied nodes.
	nodes := make([]proxy.NodeSpec, 0, len(snap.Nodes))
	for _, node := range snap.Nodes {
		if !node.Builtin {
			nodes = append(nodes, node)
		}
	}
	for _, node := range snap.Nodes {
		if node.Builtin {
			nodes = append(nodes, node)
		}
	}
	return nodes
}

func (s *serverTransport) snellTransport(host string, nodes []proxy.NodeSpec) *http.Transport {
	s.mu.Lock()
	defer s.mu.Unlock()
	if host == s.host && slices.EqualFunc(s.nodes, nodes, func(a, b proxy.NodeSpec) bool {
		return a.ID == b.ID && a.TransportEqual(b)
	}) {
		return s.transport
	}
	if s.transport != nil {
		s.transport.CloseIdleConnections()
	}
	dialer := &agentDialer{nodes: nodes, logRoute: s.logRoute}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	t.DialTLSContext = dialer.dialTLS
	s.host, s.nodes, s.transport = host, nodes, t
	return t
}

func (s *serverTransport) logRoute(route string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastRoute != route {
		s.lastRoute = route
		fmt.Printf("[agent] server route: %s\n", route)
	}
}

type agentDialer struct {
	nodes    []proxy.NodeSpec
	logRoute func(string)
	mu       sync.Mutex
	next     int
}

func (d *agentDialer) dialTLS(ctx context.Context, _ string, addr string) (net.Conn, error) {
	host, port, err := proxy.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	d.mu.Lock()
	start := d.next
	d.mu.Unlock()
	for offset := range d.nodes {
		index := (start + offset) % len(d.nodes)
		node := d.nodes[index]
		attempt, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		conn, err := dialAgentNode(attempt, node, host, uint16(port))
		cancel()
		d.mu.Lock()
		d.next = index
		if err != nil {
			d.next = (index + 1) % len(d.nodes)
		}
		d.mu.Unlock()
		if err == nil {
			d.logRoute("snell " + node.ID)
			return conn, nil
		}
		if ctx.Err() != nil {
			break
		}
	}
	return nil, errSnellUnavailable
}

func dialAgentNode(ctx context.Context, node proxy.NodeSpec, host string, port uint16) (net.Conn, error) {
	adapter, err := proxy.NewAdapter(node)
	if err != nil {
		return nil, err
	}
	raw, err := adapter.DialTCP(ctx, host, port)
	if err != nil {
		return nil, err
	}
	conn := tls.Client(raw, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
	if err := conn.HandshakeContext(ctx); err != nil {
		_ = raw.Close()
		return nil, err
	}
	return conn, nil
}

// CheckServer reads the pending-config endpoint through the configured agent route.
func CheckServer(out io.Writer) error {
	serverURL := strings.TrimRight(config.GetServerURL(), "/")
	if serverURL == "" {
		return errors.New("server URL is missing")
	}
	req, err := http.NewRequest(http.MethodGet, serverURL+"/api/miners/tarish-connectivity-check/config/pending", nil)
	if err != nil {
		return errors.New("invalid server URL")
	}
	applyServerAuthHeaders(req)
	resp, err := serverHTTPClient(httpTimeout).Do(req)
	if err != nil {
		return fmt.Errorf("server check: %s", proxy.ErrorCode(err))
	}
	defer resp.Body.Close()
	var result ReportResponse
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("agent endpoint returned HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil || !result.OK {
		return errors.New("agent endpoint returned an unexpected response")
	}
	fmt.Fprintln(out, "agent endpoint returned HTTP 200")
	return nil
}
