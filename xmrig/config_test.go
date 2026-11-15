package xmrig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"tarish/cpu"
)

func TestBuildConfigCandidatesAppleM6(t *testing.T) {
	info := &cpu.Info{Family: "apple_m6", Arch: "arm64", OS: "darwin", Cores: 12}
	got := buildConfigCandidates(info)
	want := []string{
		"apple_m6.json",
		"m6.json",
		"apple.json",
		"arm64_default.json",
		"darwin_default.json",
		"default.json",
	}

	if len(got) != len(want) {
		t.Fatalf("candidates = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("candidates = %v, want %v", got, want)
		}
	}
}

func TestSelectConfigPrefersM6(t *testing.T) {
	dir := t.TempDir()
	m6 := filepath.Join(dir, "m6.json")
	if err := os.WriteFile(m6, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	info := &cpu.Info{Family: "apple_m6", Arch: "arm64", OS: "darwin", Cores: 12, RawModel: "Apple M6"}
	got, err := SelectConfig(info, dir)
	if err != nil {
		t.Fatalf("SelectConfig: %v", err)
	}
	if got != m6 {
		t.Fatalf("SelectConfig = %q, want %q", got, m6)
	}
}

func TestSelectConfigFallsBackToGeneric(t *testing.T) {
	dir := t.TempDir()
	info := &cpu.Info{Family: "apple_m9", Arch: "arm64", OS: "darwin", Cores: 8, RawModel: "Apple M9"}

	got, err := SelectConfig(info, dir)
	if err != nil {
		t.Fatalf("SelectConfig: %v", err)
	}
	if filepath.Base(got) != "generic_8cores.json" {
		t.Fatalf("SelectConfig = %q, want generic_8cores.json", got)
	}

	data, err := os.ReadFile(got)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]interface{}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("generic config is not valid JSON: %v", err)
	}
}
