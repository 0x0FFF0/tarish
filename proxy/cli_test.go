package proxy

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"tarish/snellspec"
)

func TestCLIConfigureStdinAndStatus(t *testing.T) {
	testHome(t)
	doc := "[Proxy]\nN = snell, 198.51.100.5, 440, psk=clipsk, version=4\n"
	in := strings.NewReader(doc)
	var out, errw bytes.Buffer
	if err := HandleIO([]string{"configure", "--stdin"}, in, &out, &errw); err != nil {
		t.Fatalf("configure: %v", err)
	}
	if !strings.Contains(out.String(), "configured") {
		t.Fatalf("configure output %q", out.String())
	}
	if strings.Contains(out.String(), "clipsk") || strings.Contains(out.String(), "198.51.100.5") {
		t.Fatalf("configure leaked secrets: %q", out.String())
	}

	out.Reset()
	if err := HandleIO([]string{"status"}, strings.NewReader(""), &out, &errw); err != nil {
		t.Fatalf("status: %v", err)
	}
	s := out.String()
	if !strings.Contains(s, "proxy: disabled") {
		t.Fatalf("status after configure should stay disabled: %q", s)
	}
	if !strings.Contains(s, "configured: yes") {
		t.Fatalf("status %q", s)
	}
	if strings.Contains(s, "clipsk") || strings.Contains(s, "198.51.100.5") {
		t.Fatalf("status leaked secrets: %q", s)
	}

	out.Reset()
	if err := HandleIO([]string{"enable"}, strings.NewReader(""), &out, &errw); err != nil {
		t.Fatalf("enable: %v", err)
	}
	out.Reset()
	if err := HandleIO([]string{"status"}, strings.NewReader(""), &out, &errw); err != nil {
		t.Fatalf("status2: %v", err)
	}
	if !strings.Contains(out.String(), "proxy: enabled") {
		t.Fatalf("enabled status %q", out.String())
	}
}

func TestCLIUnknown(t *testing.T) {
	testHome(t)
	var out, errw bytes.Buffer
	err := HandleIO([]string{"nope"}, strings.NewReader(""), &out, &errw)
	if err == nil {
		t.Fatal("expected usage error")
	}
}

func TestLocalNodesSupplementSubscription(t *testing.T) {
	testHome(t)
	base := "Base = snell, 198.51.100.5, 440, psk=base-fixture, version=5\n"
	local := `Local = snell, 198.51.100.6, 440, psk="local-fixture=", version=6, tfo=true, reuse=true`
	if err := HandleIO([]string{"configure", "--stdin"}, strings.NewReader(base), &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if err := HandleIO([]string{"local-nodes", "--stdin"}, strings.NewReader(local), &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	snap, _, expired, err := store.ActiveSnapshot(now)
	if err != nil || expired || snap.NodeCount != 3 {
		t.Fatalf("want the seed, subscription and local node (expired=%t, err=%v)", expired, err)
	}
	snap, _, expired, err = store.ActiveSnapshot(now.Add(MaxCacheAge + time.Second))
	if err != nil || expired || snap.NodeCount != 1 || snap.Nodes[0].Version != "v6" || snap.Nodes[0].PSK != "local-fixture=" {
		t.Fatalf("want the local v6 node after subscription expiry (expired=%t, err=%v)", expired, err)
	}
	if _, err := snellspec.ParseDocument([]byte(local), snellspec.FormatSurge); err == nil {
		t.Fatal("panel parser accepted a local-only v6 node")
	}
}
