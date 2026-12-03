package embedded

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
)

// configManifestName records the SHA-256 of every bundled config this binary
// wrote into a share directory. It lets SyncAssets tell a config it may safely
// overwrite (untouched since the last install/sync) from one a user edited
// (which it must leave alone). The name avoids a .json suffix so config
// listings do not pick it up.
const configManifestName = ".sync-manifest"

// Assets is the embedded filesystem, set from main package. It is an fs.FS
// rather than embed.FS so tests can substitute an in-memory filesystem. The
// default behaves like the zero embed.FS: every lookup misses.
var Assets fs.FS = emptyFS{}

type emptyFS struct{}

func (emptyFS) Open(string) (fs.File, error) { return nil, fs.ErrNotExist }

// GetSharePath returns the default share path based on user permissions
func GetSharePath() string {
	if os.Geteuid() == 0 {
		return "/usr/local/share/tarish"
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "tarish")
}

// ExtractAssets extracts all embedded assets to the share directory
func ExtractAssets(destPath string) error {
	if destPath == "" {
		destPath = GetSharePath()
	}

	// Extract bin directory
	if err := extractDir("bin", destPath); err != nil {
		return fmt.Errorf("failed to extract bin: %w", err)
	}

	// Extract configs directory
	if err := extractDir("configs", destPath); err != nil {
		return fmt.Errorf("failed to extract configs: %w", err)
	}

	// Record what we wrote so a later sync can tell these apart from
	// user-edited configs.
	return writeConfigManifest(destPath, embeddedConfigHashes())
}

// SyncAssets refreshes an existing installation with this binary's embedded
// assets. Bundled xmrig binaries are always replaced. Configs are refreshed
// only when they are missing or still match what tarish last wrote; a file the
// user edited is preserved. Intended to run from the freshly installed binary
// after an update, when the updating process still holds the previous
// release's embedded files.
func SyncAssets(destPath string) error {
	if destPath == "" {
		destPath = GetSharePath()
	}

	if err := extractDir("bin", destPath); err != nil {
		return fmt.Errorf("failed to extract bin: %w", err)
	}

	if err := syncConfigs(destPath); err != nil {
		return fmt.Errorf("failed to sync configs: %w", err)
	}

	binDir := filepath.Join(destPath, "bin")
	if _, err := os.Stat(binDir); os.IsNotExist(err) {
		return nil
	}
	return filepath.Walk(binDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() && filepath.Base(path) != ".DS_Store" {
			return os.Chmod(path, 0755)
		}
		return nil
	})
}

// syncConfigs writes bundled configs that are new or untouched, and leaves
// user-edited ones in place.
func syncConfigs(destPath string) error {
	configsDir := filepath.Join(destPath, "configs")
	if err := os.MkdirAll(configsDir, 0755); err != nil {
		return err
	}

	previous := readConfigManifest(configsDir)
	embedded := embeddedConfigHashes()
	next := make(map[string]string, len(embedded))

	for name, want := range embedded {
		dest := filepath.Join(configsDir, name)
		current, err := os.ReadFile(dest)
		switch {
		case os.IsNotExist(err):
			// New config: always add it.
		case err != nil:
			return err
		case configHash(current) == want:
			next[name] = want
			continue
		case previous[name] == configHash(current):
			// Unchanged since tarish last wrote it: safe to refresh.
		default:
			// Edited by the user (or written by an install that predates the
			// manifest): keep it and remember which bundled version we declined.
			next[name] = want
			continue
		}

		data, err := fs.ReadFile(Assets, filepath.Join("configs", name))
		if err != nil {
			return err
		}
		if err := os.WriteFile(dest, data, 0644); err != nil {
			return err
		}
		next[name] = want
	}

	return writeConfigManifest(destPath, next)
}

func embeddedConfigHashes() map[string]string {
	hashes := make(map[string]string)
	entries, err := fs.ReadDir(Assets, "configs")
	if err != nil {
		return hashes
	}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		data, err := fs.ReadFile(Assets, filepath.Join("configs", entry.Name()))
		if err != nil {
			continue
		}
		hashes[entry.Name()] = configHash(data)
	}
	return hashes
}

func configHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func readConfigManifest(configsDir string) map[string]string {
	manifest := make(map[string]string)
	data, err := os.ReadFile(filepath.Join(configsDir, configManifestName))
	if err != nil {
		return manifest
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return make(map[string]string)
	}
	return manifest
}

func writeConfigManifest(destPath string, manifest map[string]string) error {
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(filepath.Join(destPath, "configs", configManifestName), data, 0644)
}

// ExtractXmrigBinary extracts only the xmrig binary for the current platform
func ExtractXmrigBinary(destPath string) (string, error) {
	if destPath == "" {
		destPath = GetSharePath()
	}

	// Find the xmrig binary for current platform
	platformName := GetPlatformName()
	binaryName := "xmrig_" + platformName

	// Walk the bin directory to find the binary
	var foundPath string
	var foundVersion string

	err := fs.WalkDir(Assets, "bin", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && d.Name() == binaryName {
			foundPath = path
			// Extract version from path (bin/6.27.0/xmrig_...)
			dir := filepath.Dir(path)
			foundVersion = filepath.Base(dir)
		}
		return nil
	})

	if err != nil {
		return "", err
	}

	if foundPath == "" {
		return "", fmt.Errorf("xmrig binary not found for platform: %s", platformName)
	}

	// Create destination directory
	destDir := filepath.Join(destPath, "bin", foundVersion)
	if err := os.MkdirAll(destDir, 0755); err != nil {
		return "", err
	}

	// Extract the binary
	destFile := filepath.Join(destDir, binaryName)
	if err := extractFile(foundPath, destFile); err != nil {
		return "", err
	}

	// Make executable
	if err := os.Chmod(destFile, 0755); err != nil {
		return "", err
	}

	return destFile, nil
}

// ExtractConfigs extracts all config files
func ExtractConfigs(destPath string) error {
	if destPath == "" {
		destPath = GetSharePath()
	}

	return extractDir("configs", destPath)
}

// GetEmbeddedConfig reads a config file directly from embedded assets
func GetEmbeddedConfig(name string) ([]byte, error) {
	path := filepath.Join("configs", name)
	return fs.ReadFile(Assets, path)
}

// ListEmbeddedConfigs returns all embedded config file names
func ListEmbeddedConfigs() ([]string, error) {
	entries, err := fs.ReadDir(Assets, "configs")
	if err != nil {
		return nil, err
	}

	var configs []string
	for _, entry := range entries {
		if !entry.IsDir() && filepath.Ext(entry.Name()) == ".json" {
			configs = append(configs, entry.Name())
		}
	}

	return configs, nil
}

// GetPlatformName returns the platform identifier (e.g., "macos_arm64")
func GetPlatformName() string {
	osName := runtime.GOOS
	if osName == "darwin" {
		osName = "macos"
	}
	return fmt.Sprintf("%s_%s", osName, runtime.GOARCH)
}

// extractDir extracts an embedded directory to destination
func extractDir(srcDir, destBase string) error {
	if _, err := fs.Stat(Assets, srcDir); os.IsNotExist(err) {
		return nil
	}
	return fs.WalkDir(Assets, srcDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		// Skip .DS_Store files
		if d.Name() == ".DS_Store" {
			return nil
		}

		destPath := filepath.Join(destBase, path)

		if d.IsDir() {
			return os.MkdirAll(destPath, 0755)
		}

		return extractFile(path, destPath)
	})
}

// extractFile extracts a single file from embedded assets
func extractFile(srcPath, destPath string) error {
	// Read from embedded
	data, err := fs.ReadFile(Assets, srcPath)
	if err != nil {
		return err
	}

	// Ensure parent directory exists
	if err := os.MkdirAll(filepath.Dir(destPath), 0755); err != nil {
		return err
	}

	// Write to destination
	if err := os.WriteFile(destPath, data, 0644); err != nil {
		return err
	}

	return nil
}
