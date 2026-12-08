package agent

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tarish/config"
	"tarish/proxy"
)

func TestAgentDialFailureFallsBackWithIntactPost(t *testing.T) {
	setTestHome(t)
	if err := config.SetServerProxyEnabled(true); err != nil {
		t.Fatal(err)
	}
	// Reserve a local endpoint that immediately closes each Snell connection.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	doc := "Broken = snell, 127.0.0.1, " + port + ", psk=fixture, version=6"
	if err := proxy.HandleIO([]string{"local-nodes", "--stdin"}, strings.NewReader(doc), io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}

	var received atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		received.Add(1)
		body, err := io.ReadAll(req.Body)
		if err != nil || string(body) != "report body" {
			t.Errorf("unexpected fallback body %q (%v)", body, err)
		}
		if req.Method != http.MethodPost || req.Header.Get("CF-Access-Client-Secret") != "access-fixture" {
			t.Error("fallback lost the agent method or Access header")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	defaultTransport := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = defaultTransport })

	req, err := http.NewRequest(http.MethodPost, server.URL+"/api/report", bytes.NewBufferString("report body"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("CF-Access-Client-Secret", "access-fixture")
	client := &http.Client{Timeout: 5 * time.Second, Transport: &serverTransport{}}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent || received.Load() != 1 {
		t.Fatalf("HTTP %d after %d POSTs", resp.StatusCode, received.Load())
	}
}
