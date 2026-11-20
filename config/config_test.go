package config

import (
	"os"
	"strings"
	"testing"
)

func TestConfigDirUsesTarishHomeOverride(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TARISH_HOME", tmp)
	t.Setenv("TARISH_USER", "tester")
	t.Setenv("SUDO_USER", "")

	dir, err := ConfigDir()
	if err != nil {
		t.Fatalf("ConfigDir() error = %v", err)
	}

	want := tmp + "/.local/share/tarish"
	if dir != want {
		t.Fatalf("ConfigDir() = %q, want %q", dir, want)
	}
}

func TestServerToggleKeepsStoredServerConfig(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TARISH_HOME", tmp)
	t.Setenv("TARISH_USER", "tester")
	t.Setenv("SUDO_USER", "")

	if err := SetServerURL("https://miner.example"); err != nil {
		t.Fatalf("SetServerURL() error = %v", err)
	}
	if err := SetServerAgentKey("secret-agent-key"); err != nil {
		t.Fatalf("SetServerAgentKey() error = %v", err)
	}

	if !IsServerEnabled() {
		t.Fatal("IsServerEnabled() = false, want true when URL is configured and toggle is unset")
	}

	if err := SetServerEnabled(false); err != nil {
		t.Fatalf("SetServerEnabled(false) error = %v", err)
	}

	if IsServerEnabled() {
		t.Fatal("IsServerEnabled() = true, want false after explicit disable")
	}
	if got := GetServerURL(); got != "https://miner.example" {
		t.Fatalf("GetServerURL() = %q, want configured URL to remain stored", got)
	}
	if got := GetServerAgentKey(); got != "secret-agent-key" {
		t.Fatalf("GetServerAgentKey() = %q, want configured key to remain stored", got)
	}
}

func TestProxyDefaultDisabledAndTLSGuard(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TARISH_HOME", tmp)
	t.Setenv("TARISH_USER", "tester")
	t.Setenv("SUDO_USER", "")

	if IsProxyEnabled() {
		t.Fatal("proxy must default to disabled")
	}
	if err := TLSDisableAllowed(); err != nil {
		t.Fatalf("tls disable allowed when proxy off: %v", err)
	}
	if err := SetProxyEnabled(true); err != nil {
		t.Fatal(err)
	}
	if err := TLSDisableAllowed(); err == nil {
		t.Fatal("tls disable must fail while proxy enabled")
	}
}

func TestServerSettingsReportsUnreadableConfig(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TARISH_HOME", tmp)
	t.Setenv("TARISH_USER", "tester")
	t.Setenv("SUDO_USER", "")

	if err := SetServerURL("https://miner.example"); err != nil {
		t.Fatalf("SetServerURL() error = %v", err)
	}
	enabled, url, err := ServerSettings()
	if err != nil || !enabled || url != "https://miner.example" {
		t.Fatalf("ServerSettings() = %v, %q, %v; want true, configured URL, nil", enabled, url, err)
	}

	// A config caught mid-rewrite: Load falls back to defaults, but
	// ServerSettings must report the failure rather than "disabled".
	path, err := configPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"server_url": "https://mi`), 0644); err != nil {
		t.Fatal(err)
	}
	if IsServerEnabled() {
		t.Fatal("IsServerEnabled() = true for a truncated config, want the default false")
	}
	if _, _, err := ServerSettings(); err == nil {
		t.Fatal("ServerSettings() error = nil for a truncated config, want an error")
	}
}

func TestServerSettingsWithoutConfigIsDisabled(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TARISH_HOME", tmp)
	t.Setenv("TARISH_USER", "tester")
	t.Setenv("SUDO_USER", "")

	enabled, url, err := ServerSettings()
	if err != nil || enabled || url != "" {
		t.Fatalf("ServerSettings() = %v, %q, %v; want false, empty, nil", enabled, url, err)
	}
}

func TestSaveReplacesConfigWithoutLeftovers(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TARISH_HOME", tmp)
	t.Setenv("TARISH_USER", "tester")
	t.Setenv("SUDO_USER", "")

	for _, url := range []string{"https://a.example", "https://b.example"} {
		if err := SetServerURL(url); err != nil {
			t.Fatalf("SetServerURL(%q) error = %v", url, err)
		}
	}
	if got := GetServerURL(); got != "https://b.example" {
		t.Fatalf("GetServerURL() = %q, want the last saved URL", got)
	}
	dir, err := ConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			t.Fatalf("Save left temp file %s behind", e.Name())
		}
	}
}
