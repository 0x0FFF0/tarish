package embedded

import (
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
)

// setAssets swaps the embedded filesystem for a test one and returns a
// restore function. Tests may call it repeatedly to simulate a release bump.
func setAssets(files map[string]string) func() {
	orig := Assets
	mfs := fstest.MapFS{}
	for name, content := range files {
		mfs[name] = &fstest.MapFile{Data: []byte(content)}
	}
	Assets = mfs
	return func() { Assets = orig }
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func TestExtractAssetsWritesConfigManifest(t *testing.T) {
	dir := t.TempDir()
	defer setAssets(map[string]string{
		"configs/a.json":       `{"v":1}`,
		"bin/1.0.0/xmrig_test": "old",
	})()

	if err := ExtractAssets(dir); err != nil {
		t.Fatalf("ExtractAssets: %v", err)
	}

	manifest := readConfigManifest(filepath.Join(dir, "configs"))
	if got := manifest["a.json"]; got != configHash([]byte(`{"v":1}`)) {
		t.Fatalf("manifest a.json = %q, want hash of extracted config", got)
	}
}

func TestSyncAssetsRefreshesUntouchedConfigsAndBinaries(t *testing.T) {
	dir := t.TempDir()
	restore := setAssets(map[string]string{
		"configs/a.json":       `{"v":1}`,
		"bin/1.0.0/xmrig_test": "old",
	})
	if err := ExtractAssets(dir); err != nil {
		t.Fatalf("ExtractAssets: %v", err)
	}
	restore()

	restore = setAssets(map[string]string{
		"configs/a.json":       `{"v":2}`,
		"configs/new.json":     `{"new":true}`,
		"bin/2.0.0/xmrig_test": "new",
	})
	defer restore()

	if err := SyncAssets(dir); err != nil {
		t.Fatalf("SyncAssets: %v", err)
	}

	if got := readFile(t, filepath.Join(dir, "configs", "a.json")); got != `{"v":2}` {
		t.Fatalf("a.json = %q, want refreshed config", got)
	}
	if got := readFile(t, filepath.Join(dir, "configs", "new.json")); got != `{"new":true}` {
		t.Fatalf("new.json = %q, want new config added", got)
	}

	info, err := os.Stat(filepath.Join(dir, "bin", "2.0.0", "xmrig_test"))
	if err != nil {
		t.Fatalf("stat new binary: %v", err)
	}
	if info.Mode()&0111 == 0 {
		t.Fatalf("new binary mode = %v, want executable", info.Mode())
	}
}

func TestSyncAssetsPreservesUserEditedConfig(t *testing.T) {
	dir := t.TempDir()
	restore := setAssets(map[string]string{"configs/a.json": `{"v":1}`})
	if err := ExtractAssets(dir); err != nil {
		t.Fatalf("ExtractAssets: %v", err)
	}
	restore()

	userConfig := `{"user":"edited"}`
	if err := os.WriteFile(filepath.Join(dir, "configs", "a.json"), []byte(userConfig), 0644); err != nil {
		t.Fatalf("edit config: %v", err)
	}

	for _, release := range []string{`{"v":2}`, `{"v":3}`} {
		restore = setAssets(map[string]string{"configs/a.json": release})
		if err := SyncAssets(dir); err != nil {
			t.Fatalf("SyncAssets(%s): %v", release, err)
		}
		restore()

		if got := readFile(t, filepath.Join(dir, "configs", "a.json")); got != userConfig {
			t.Fatalf("a.json = %q after syncing %s, want user config preserved", got, release)
		}
	}
}

func TestSyncAssetsPreservesConfigWithNoManifest(t *testing.T) {
	dir := t.TempDir()
	configsDir := filepath.Join(dir, "configs")
	if err := os.MkdirAll(configsDir, 0755); err != nil {
		t.Fatalf("mkdir configs: %v", err)
	}
	existing := `{"installed":"before-manifest"}`
	if err := os.WriteFile(filepath.Join(configsDir, "a.json"), []byte(existing), 0644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	defer setAssets(map[string]string{"configs/a.json": `{"v":2}`})()

	if err := SyncAssets(dir); err != nil {
		t.Fatalf("SyncAssets: %v", err)
	}
	if got := readFile(t, filepath.Join(configsDir, "a.json")); got != existing {
		t.Fatalf("a.json = %q, want pre-manifest config preserved", got)
	}
}
