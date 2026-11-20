package xmrig

import (
	"os"
	"path/filepath"
	"testing"

	"tarish/cpu"
)

func stubLAN(t *testing.T, outbound, iface string) {
	t.Helper()
	oldOut, oldIface := outboundLANIP, interfaceLANIP
	outboundLANIP = func() string { return outbound }
	interfaceLANIP = func() string { return iface }
	t.Cleanup(func() { outboundLANIP, interfaceLANIP = oldOut, oldIface })
}

func TestBuildWorkerID(t *testing.T) {
	tests := []struct {
		name     string
		outbound string
		iface    string
		prev     string
		want     string
	}{
		{"uses the LAN address", "192.168.8.4", "192.168.8.4", "192-168-8-4", "192-168-8-4"},
		{"follows a real LAN address change", "192.168.10.32", "192.168.10.32", "192-168-10-37", "192-168-10-32"},
		{"keeps prev while the network is down", "", "", "192-168-8-4", "192-168-8-4"},
		{"keeps prev over a stray interface address", "", "172.17.0.1", "192-168-8-4", "192-168-8-4"},
		{"replaces a TUN fake-IP id", "", "192.168.8.4", "198-18-0-1", "192-168-8-4"},
		{"replaces a link-local id", "", "192.168.8.4", "169-254-3-7", "192-168-8-4"},
		{"replaces an unknown id", "", "192.168.8.4", "unknown", "192-168-8-4"},
		{"first run without network uses an interface", "", "10.0.0.5", "", "10-0-0-5"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stubLAN(t, tt.outbound, tt.iface)
			if got := buildWorkerID(tt.prev); got != tt.want {
				t.Fatalf("buildWorkerID(%q) = %q, want %q", tt.prev, got, tt.want)
			}
		})
	}
}

func TestPreviousWorkerID(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "xmrig_runtime.json")
	if got := previousWorkerID(path); got != "" {
		t.Fatalf("previousWorkerID(missing) = %q, want empty", got)
	}
	if err := os.WriteFile(path, []byte(`{"api":{"id":"m4-0","worker-id":"192-168-8-4"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := previousWorkerID(path); got != "192-168-8-4" {
		t.Fatalf("previousWorkerID() = %q, want 192-168-8-4", got)
	}
}

func TestManagedRuntimeKeepsWorkerIDWithoutLAN(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TARISH_HOME", home)
	t.Setenv("TARISH_USER", "tester")
	t.Setenv("SUDO_USER", "")

	src := filepath.Join(home, "cpu.json")
	if err := os.WriteFile(src, []byte(`{"api":{"id":null,"worker-id":null},"http":{"enabled":true,"port":8181},"pools":[{"url":"x:1"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	rtDir := filepath.Join(home, "private", "runtime")
	opts := ManagedOptions{RuntimeDir: rtDir, TokenPath: filepath.Join(home, "private", "http_token")}
	cpuInfo := &cpu.Info{Family: "apple_m4"}

	stubLAN(t, "192.168.8.4", "192.168.8.4")
	if _, err := PrepareManagedRuntime(src, cpuInfo, opts); err != nil {
		t.Fatal(err)
	}

	// The miner restarts while the network is down: the id must survive.
	stubLAN(t, "", "172.17.0.1")
	path, err := PrepareManagedRuntime(src, cpuInfo, opts)
	if err != nil {
		t.Fatal(err)
	}
	api := readRaw(t, path)["api"].(map[string]interface{})
	if api["worker-id"] != "192-168-8-4" {
		t.Fatalf("worker-id = %v after a restart without network, want 192-168-8-4", api["worker-id"])
	}
}
