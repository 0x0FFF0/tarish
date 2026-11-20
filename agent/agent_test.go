package agent

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"tarish/config"
)

func setTestHome(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("TARISH_HOME", tmp)
	t.Setenv("TARISH_USER", "tester")
	t.Setenv("SUDO_USER", "")
	return tmp
}

func TestServerTargetKeepsURLWhenConfigUnreadable(t *testing.T) {
	setTestHome(t)
	if err := config.SetServerURL("https://new.example"); err != nil {
		t.Fatal(err)
	}

	url, stop, err := serverTarget("https://old.example")
	if err != nil || stop != "" || url != "https://new.example" {
		t.Fatalf("serverTarget() = %q, %q, %v; want the configured URL", url, stop, err)
	}

	dir, err := config.ConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tarish.json"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	url, stop, err = serverTarget("https://old.example")
	if err == nil || stop != "" || url != "https://old.example" {
		t.Fatalf("serverTarget() with an empty config = %q, %q, %v; want the last URL kept and an error", url, stop, err)
	}
}

func TestServerTargetStopsWhenDisabled(t *testing.T) {
	setTestHome(t)
	if err := config.SetServerURL("https://new.example"); err != nil {
		t.Fatal(err)
	}
	if err := config.SetServerEnabled(false); err != nil {
		t.Fatal(err)
	}
	if _, stop, err := serverTarget("https://new.example"); err != nil || stop == "" {
		t.Fatalf("serverTarget() stop = %q, err = %v; want a stop reason", stop, err)
	}
}

func TestEnsureDaemonSkipsWhenDisabled(t *testing.T) {
	setTestHome(t)
	started, err := EnsureDaemon()
	if started || err != nil {
		t.Fatalf("EnsureDaemon() = %v, %v with no server configured; want false, nil", started, err)
	}
}

func TestRemoveDaemonPIDIfOnlyRemovesOwnPID(t *testing.T) {
	setTestHome(t)
	if err := saveDaemonPID(200); err != nil {
		t.Fatal(err)
	}

	removeDaemonPIDIf(100) // an older agent being reaped
	data, err := os.ReadFile(daemonPIDFile())
	if err != nil || string(data) != strconv.Itoa(200) {
		t.Fatalf("PID file = %q, %v; want the newer agent's PID kept", data, err)
	}

	removeDaemonPIDIf(200)
	if _, err := os.Stat(daemonPIDFile()); !os.IsNotExist(err) {
		t.Fatalf("PID file still present after its own agent exited: %v", err)
	}
}
