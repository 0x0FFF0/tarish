package xmrig

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"tarish/config"
	"tarish/cpu"
	"tarish/embedded"
	"tarish/userctx"
)

// TLS connection constants for xmrig-proxy
const (
	TLSPoolURL     = "173.249.207.156:2083"
	TLSFingerprint = "A1562B61C08AE4DE4218D0637A9E44984C11750A2F4C81D308A61D8553F19FD7"
	NonTLSPoolURL  = "173.249.207.156:3333"
)

// Config represents the xmrig configuration structure (partial)
type Config struct {
	Autosave    bool        `json:"autosave,omitempty"`
	CPU         interface{} `json:"cpu,omitempty"`
	DonateLevel int         `json:"donate-level,omitempty"`
	Pools       []Pool      `json:"pools,omitempty"`
	HTTP        *HTTPConfig `json:"http,omitempty"`
	// Store all other fields
	Raw map[string]interface{} `json:"-"`
}

// Pool represents a mining pool configuration
type Pool struct {
	URL       string `json:"url"`
	User      string `json:"user"`
	Pass      string `json:"pass,omitempty"`
	Keepalive bool   `json:"keepalive,omitempty"`
	TLS       bool   `json:"tls,omitempty"`
}

// HTTPConfig represents xmrig's HTTP API configuration
type HTTPConfig struct {
	Enabled     bool   `json:"enabled"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	AccessToken string `json:"access-token,omitempty"`
	Restricted  bool   `json:"restricted"`
}

const defaultHTTPPort = 8181

var listenPort = func(host string, port int) (net.Listener, error) {
	return net.Listen("tcp", fmt.Sprintf("%s:%d", host, port))
}

// SelectConfig finds the most appropriate config file for the detected CPU.
// If no static config file matches, it logs an error and generates a generic
// config based on core count so mining can still proceed.
func SelectConfig(cpuInfo *cpu.Info, configsPath string) (string, error) {
	// List of config file candidates in priority order
	candidates := buildConfigCandidates(cpuInfo)

	for _, candidate := range candidates {
		configPath := filepath.Join(configsPath, candidate)
		if _, err := os.Stat(configPath); err == nil {
			return configPath, nil
		}

		// The config may be embedded in a newer tarish binary while the
		// on-disk configs directory is from an older install (auto-update
		// only replaces the binary). Extract it so new CPU configs take
		// effect without requiring a reinstall.
		if data, err := embedded.GetEmbeddedConfig(candidate); err == nil {
			if err := os.MkdirAll(configsPath, 0755); err == nil {
				if err := os.WriteFile(configPath, data, 0644); err == nil {
					return configPath, nil
				}
			}
		}
	}

	// No static config found. This is an operational error: the detected CPU
	// has no tuned config in this tarish build. Log it to stderr (captured by
	// the launchd/systemd/daemon logs) and fall back to a generated config so
	// the miner still starts.
	fmt.Fprintf(os.Stderr,
		"[ERROR] no config found for CPU %q (family: %s) in %s; tried %s; falling back to a generated generic config for %d cores\n",
		cpuInfo.RawModel, cpuInfo.Family, configsPath, strings.Join(candidates, ", "), cpuInfo.Cores)
	fmt.Printf("  No static config found, generating generic config for %d cores...\n", cpuInfo.Cores)
	genericPath, err := generateGenericConfig(cpuInfo, configsPath)
	if err != nil {
		return "", fmt.Errorf("no suitable config found for CPU: %s (family: %s): %w", cpuInfo.RawModel, cpuInfo.Family, err)
	}
	return genericPath, nil
}

// buildConfigCandidates returns a prioritized list of config filenames to try
func buildConfigCandidates(cpuInfo *cpu.Info) []string {
	var candidates []string

	// 1. Exact family match (e.g., apple_m3_pro.json)
	candidates = append(candidates, cpuInfo.Family+".json")

	// 2. Short form match for Apple chips (e.g., m3pro.json, m1.json)
	shortName := getShortName(cpuInfo.Family)
	if shortName != "" {
		candidates = append(candidates, shortName+".json")
	}

	// 3. Base family match (e.g., apple_m3.json for apple_m3_pro)
	baseFamily := getBaseFamily(cpuInfo.Family)
	if baseFamily != cpuInfo.Family {
		candidates = append(candidates, baseFamily+".json")
		// Also try short form of base family (e.g., m3.json)
		baseShort := getShortName(baseFamily)
		if baseShort != "" {
			candidates = append(candidates, baseShort+".json")
		}
	}

	// 4. Vendor match (e.g., apple.json, intel.json, amd.json)
	vendor := getVendor(cpuInfo.Family)
	if vendor != "" && vendor != cpuInfo.Family && vendor != baseFamily {
		candidates = append(candidates, vendor+".json")
	}

	// 5. Architecture-specific default (e.g., arm64_default.json)
	candidates = append(candidates, cpuInfo.Arch+"_default.json")

	// 6. OS-specific default (e.g., darwin_default.json)
	candidates = append(candidates, cpuInfo.OS+"_default.json")

	// 7. Generic fallback
	candidates = append(candidates, "default.json")

	return candidates
}

// generateGenericConfig creates a config file dynamically based on CPU core count
// and vendor information. It writes the config to configsPath/generic_NNcores.json
// and returns the path.
func generateGenericConfig(cpuInfo *cpu.Info, configsPath string) (string, error) {
	cores := cpuInfo.Cores
	if cores < 1 {
		cores = 1
	}

	// Build thread index array [0, 1, ..., cores-1]
	threads := make([]int, cores)
	for i := 0; i < cores; i++ {
		threads[i] = i
	}

	// Determine ASM optimization based on vendor
	asmMode := "auto"
	vendor := getVendor(cpuInfo.Family)
	if vendor == "amd" || strings.Contains(strings.ToLower(cpuInfo.RawModel), "amd") {
		asmMode = "ryzen"
	} else if vendor == "intel" || strings.Contains(strings.ToLower(cpuInfo.RawModel), "intel") {
		asmMode = "intel"
	}

	// Scale settings based on core count
	hugePages := true
	hugePagesJit := cores >= 8
	memoryPool := cores >= 8
	oneGbPages := cores >= 16
	priority := 5

	// For low-core machines, reduce priority to avoid starving the system
	if cores <= 2 {
		priority = 3
	} else if cores <= 4 {
		priority = 4
	}

	// Build the config structure
	config := map[string]interface{}{
		"api": map[string]interface{}{
			"id":        nil,
			"worker-id": nil,
		},
		"http": map[string]interface{}{
			"enabled":      true,
			"host":         "0.0.0.0",
			"port":         8181,
			"access-token": "Hello2025@",
			"restricted":   false,
		},
		"autosave":   false,
		"background": false,
		"colors":     true,
		"title":      true,
		"randomx": map[string]interface{}{
			"init":                     -1,
			"init-avx2":                -1,
			"mode":                     "fast",
			"1gb-pages":                oneGbPages,
			"rdmsr":                    true,
			"wrmsr":                    cores >= 8,
			"cache_qos":                false,
			"numa":                     true,
			"scratchpad_prefetch_mode": 1,
		},
		"cpu": map[string]interface{}{
			"enabled":          true,
			"huge-pages":       hugePages,
			"huge-pages-jit":   hugePagesJit,
			"hw-aes":           nil,
			"priority":         priority,
			"memory-pool":      memoryPool,
			"yield":            false,
			"max-threads-hint": 100,
			"asm":              asmMode,
			"argon2-impl":      nil,
			"rx":               threads,
		},
		"opencl": map[string]interface{}{
			"enabled":   false,
			"cache":     true,
			"loader":    nil,
			"cn-lite/0": false,
			"cn/0":      false,
		},
		"cuda": map[string]interface{}{
			"enabled":   false,
			"loader":    nil,
			"cn-lite/0": false,
			"cn/0":      false,
		},
		"log-file":          "/usr/local/share/tarish/log/xmrig.log",
		"donate-level":      0,
		"donate-over-proxy": 0,
		"pools": []map[string]interface{}{
			{
				"algo":             "RandomX",
				"coin":             nil,
				"url":              NonTLSPoolURL,
				"user":             "12EdCKM7ZWXGTMk3oVbS1XEuErrDfZdmmdGw5LTXBnecnwqavxPoZoE6vCjQ7oYnfURxG1bUUo2au5d6j2Trz8U4r2H",
				"pass":             "x",
				"rig-id":           nil,
				"nicehash":         false,
				"keepalive":        true,
				"enabled":          true,
				"tls":              false,
				"sni":              false,
				"tls-fingerprint":  nil,
				"daemon":           false,
				"socks5":           nil,
				"self-select":      nil,
				"submit-to-origin": false,
			},
		},
		"retries":     5,
		"retry-pause": 5,
		"print-time":  60,
		"syslog":      false,
		"tls": map[string]interface{}{
			"enabled":      false,
			"protocols":    nil,
			"cert":         nil,
			"cert_key":     nil,
			"ciphers":      nil,
			"ciphersuites": nil,
			"dhparam":      nil,
		},
		"dns": map[string]interface{}{
			"ipv6": false,
			"ttl":  30,
		},
		"user-agent":       nil,
		"verbose":          0,
		"watch":            true,
		"pause-on-battery": false,
		"pause-on-active":  false,
	}

	// Write the generic config file
	configName := fmt.Sprintf("generic_%dcores.json", cores)
	configPath := filepath.Join(configsPath, configName)

	output, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return "", fmt.Errorf("failed to generate generic config: %w", err)
	}
	output = append(output, '\n')

	// Ensure configs directory exists
	if err := os.MkdirAll(configsPath, 0755); err != nil {
		return "", fmt.Errorf("failed to create configs directory: %w", err)
	}

	if err := os.WriteFile(configPath, output, 0644); err != nil {
		return "", fmt.Errorf("failed to write generic config: %w", err)
	}

	return configPath, nil
}

// getShortName converts family to short config name (e.g., apple_m3_pro -> m3pro)
func getShortName(family string) string {
	// Handle Apple Silicon short names
	if strings.HasPrefix(family, "apple_m") {
		// Remove "apple_" prefix
		name := strings.TrimPrefix(family, "apple_")
		// Remove underscores (m3_pro -> m3pro)
		name = strings.ReplaceAll(name, "_", "")
		return name
	}

	// Handle AMD Ryzen (e.g., amd_ryzen9 -> ryzen9)
	if strings.HasPrefix(family, "amd_") {
		return strings.TrimPrefix(family, "amd_")
	}

	// Handle Intel (e.g., intel_i9 -> i9)
	if strings.HasPrefix(family, "intel_") {
		return strings.TrimPrefix(family, "intel_")
	}

	return ""
}

// getBaseFamily extracts the base family (e.g., "apple_m3" from "apple_m3_pro")
func getBaseFamily(family string) string {
	// Map variant suffixes to their base
	variants := []string{"_ultra", "_max", "_pro"}
	for _, suffix := range variants {
		if strings.HasSuffix(family, suffix) {
			return strings.TrimSuffix(family, suffix)
		}
	}

	// Handle intel/amd specific variants
	if strings.HasPrefix(family, "intel_i") || strings.HasPrefix(family, "amd_ryzen") {
		return getVendor(family)
	}

	return family
}

// getVendor extracts the vendor from family (e.g., "apple" from "apple_m3_pro")
func getVendor(family string) string {
	if strings.HasPrefix(family, "apple") {
		return "apple"
	}
	if strings.HasPrefix(family, "intel") {
		return "intel"
	}
	if strings.HasPrefix(family, "amd") {
		return "amd"
	}
	return ""
}

// GetInstalledConfigPath returns the path to installed configs directory
func GetInstalledConfigPath() string {
	// 1. Check user-local path (~/.local/share/tarish/configs)
	if home, err := userctx.HomeDir(); err == nil && home != "" {
		userPath := filepath.Join(home, ".local", "share", "tarish", "configs")
		if _, err := os.Stat(userPath); err == nil {
			return userPath
		}
	}

	// 2. Check standard system installation path
	installPath := "/usr/local/share/tarish/configs"
	if _, err := os.Stat(installPath); err == nil {
		return installPath
	}

	// Fallback to relative path (for development)
	execPath, err := os.Executable()
	if err == nil {
		execDir := filepath.Dir(execPath)
		devPath := filepath.Join(execDir, "configs")
		if _, err := os.Stat(devPath); err == nil {
			return devPath
		}
	}

	// Try current working directory
	cwd, _ := os.Getwd()
	cwdPath := filepath.Join(cwd, "configs")
	if _, err := os.Stat(cwdPath); err == nil {
		return cwdPath
	}

	// Fallback: extract from embedded assets on-demand
	fmt.Println("  Extracting configs from embedded assets...")
	if err := embedded.ExtractConfigs(""); err == nil {
		return embedded.GetSharePath()
	}

	return installPath // Return default even if not found
}

// LoadConfig loads and parses an xmrig config file
func LoadConfig(configPath string) (*Config, error) {
	data, err := os.ReadFile(configPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read config: %w", err)
	}

	// Parse into raw map first to preserve all fields
	var raw map[string]interface{}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("failed to parse config: %w", err)
	}

	// Parse into struct
	var config Config
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("failed to parse config: %w", err)
	}

	config.Raw = raw
	return &config, nil
}

// GetConfigForCurrentSystem detects CPU and returns the appropriate config path
func GetConfigForCurrentSystem() (string, *cpu.Info, error) {
	cpuInfo, err := cpu.Detect()
	if err != nil {
		return "", nil, fmt.Errorf("failed to detect CPU: %w", err)
	}

	configsPath := GetInstalledConfigPath()
	configPath, err := SelectConfig(cpuInfo, configsPath)
	if err != nil {
		return "", cpuInfo, err
	}

	return configPath, cpuInfo, nil
}

// ListAvailableConfigs returns all config files in the configs directory
func ListAvailableConfigs() ([]string, error) {
	configsPath := GetInstalledConfigPath()
	entries, err := os.ReadDir(configsPath)
	if err != nil {
		// Fallback to embedded configs list
		return embedded.ListEmbeddedConfigs()
	}

	var configs []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".json") {
			configs = append(configs, entry.Name())
		}
	}

	return configs, nil
}

// GetDataDir returns the tarish data directory path
func GetDataDir() string {
	home, err := userctx.HomeDir()
	if err != nil || home == "" {
		home = "/tmp"
	}
	return filepath.Join(home, ".tarish")
}

// EnsureDataDir creates the data directory if it doesn't exist
func EnsureDataDir() error {
	dataDir := GetDataDir()
	return os.MkdirAll(dataDir, 0755)
}

// GetPIDFile returns the path to the PID file
func GetPIDFile() string {
	// Store PID file in the log directory which is world-writable
	return filepath.Join(GetLogDir(), "xmrig.pid")
}

// GetLogDir returns the log directory path
func GetLogDir() string {
	// Base it on where configs are installed
	configPath := GetInstalledConfigPath()
	// configPath is .../tarish/configs, so dir is .../tarish
	baseDir := filepath.Dir(configPath)
	return filepath.Join(baseDir, "log")
}

// GetLogFile returns the path to the log file
func GetLogFile() string {
	return filepath.Join(GetLogDir(), "xmrig.log")
}

// EnsureLogDir creates the log directory if it doesn't exist
func EnsureLogDir() error {
	// Try to create with 777 permissions
	// Note: umask might still restrict this, but we try our best
	if err := os.MkdirAll(GetLogDir(), 0777); err != nil {
		return err
	}
	// Force permissions if we own the directory or have rights
	os.Chmod(GetLogDir(), 0777)
	return nil
}

// GetBinPath returns the binary search path based on OS
func GetBinPath() string {
	// Check installed location first
	installPath := "/usr/local/share/tarish/bin"
	if _, err := os.Stat(installPath); err == nil {
		return installPath
	}

	// Check relative to executable
	execPath, err := os.Executable()
	if err == nil {
		binPath := filepath.Join(filepath.Dir(execPath), "bin")
		if _, err := os.Stat(binPath); err == nil {
			return binPath
		}
	}

	// Check current directory
	cwd, _ := os.Getwd()
	cwdBin := filepath.Join(cwd, "bin")
	if _, err := os.Stat(cwdBin); err == nil {
		return cwdBin
	}

	return installPath
}

// GetPlatformName returns the platform identifier used in binary names
func GetPlatformName() string {
	osName := runtime.GOOS
	if osName == "darwin" {
		osName = "macos"
	}
	return fmt.Sprintf("%s_%s", osName, runtime.GOARCH)
}

func normalizeHTTPConfig(raw map[string]interface{}) error {
	httpSection, ok := raw["http"].(map[string]interface{})
	if !ok {
		httpSection = make(map[string]interface{})
		raw["http"] = httpSection
	}

	host, _ := httpSection["host"].(string)
	if strings.TrimSpace(host) == "" {
		host = "0.0.0.0"
		httpSection["host"] = host
	}

	port := defaultHTTPPort
	if p, ok := httpSection["port"].(float64); ok && int(p) > 0 {
		port = int(p)
	}

	selectedPort, err := chooseAvailablePort(host, port)
	if err != nil {
		return fmt.Errorf("failed to reserve xmrig HTTP API port: %w", err)
	}
	httpSection["port"] = selectedPort

	return nil
}

func chooseAvailablePort(host string, preferredPort int) (int, error) {
	if preferredPort <= 0 {
		preferredPort = defaultHTTPPort
	}

	if canListen(host, preferredPort) {
		return preferredPort, nil
	}

	ephemeral, err := listenOnPort(host, 0)
	if err != nil {
		return 0, err
	}
	defer ephemeral.Close()

	addr, ok := ephemeral.Addr().(*net.TCPAddr)
	if !ok || addr.Port == 0 {
		return 0, fmt.Errorf("could not determine allocated port")
	}

	return addr.Port, nil
}

func canListen(host string, port int) bool {
	ln, err := listenPort(host, port)
	if err != nil {
		return false
	}
	ln.Close()
	return true
}

func listenOnPort(host string, port int) (net.Listener, error) {
	return listenPort(host, port)
}

// applyTLSPoolSettings modifies the pools section of a raw xmrig config
// based on the tarish tls-xmrig-proxy setting. When enabled, the primary
// pool is switched to the TLS endpoint with fingerprint verification, and
// the non-TLS endpoint is added as a fallback.
func applyTLSPoolSettings(raw map[string]interface{}) {
	tlsEnabled := config.IsTLSXmrigProxyEnabled()

	poolsRaw, ok := raw["pools"].([]interface{})
	if !ok || len(poolsRaw) == 0 {
		return
	}

	// Get the first pool as template for user/pass/algo
	firstPool, ok := poolsRaw[0].(map[string]interface{})
	if !ok {
		return
	}

	if tlsEnabled {
		// Set primary pool to TLS endpoint
		firstPool["url"] = TLSPoolURL
		firstPool["tls"] = true
		firstPool["tls-fingerprint"] = TLSFingerprint
		firstPool["keepalive"] = true

		// Build a non-TLS fallback pool entry (copy key fields from primary)
		fallbackPool := map[string]interface{}{
			"algo":             firstPool["algo"],
			"coin":             firstPool["coin"],
			"url":              NonTLSPoolURL,
			"user":             firstPool["user"],
			"pass":             firstPool["pass"],
			"rig-id":           firstPool["rig-id"],
			"nicehash":         false,
			"keepalive":        true,
			"enabled":          true,
			"tls":              false,
			"sni":              false,
			"tls-fingerprint":  nil,
			"daemon":           false,
			"socks5":           nil,
			"self-select":      nil,
			"submit-to-origin": false,
		}

		// Replace pools: TLS primary + non-TLS fallback
		raw["pools"] = []interface{}{firstPool, fallbackPool}
	} else {
		// TLS disabled: ensure pool uses the non-TLS endpoint
		firstPool["url"] = NonTLSPoolURL
		firstPool["tls"] = false
		firstPool["tls-fingerprint"] = nil

		// Keep only the non-TLS pool (remove any TLS fallback that might exist)
		raw["pools"] = []interface{}{firstPool}
	}
}

// getShortCPUName returns a concise identifier for the CPU family.
// Apple Silicon: apple_m3_max → m3max, AMD specific: 5900x → 5900x
func getShortCPUName(family string) string {
	if short := getShortName(family); short != "" {
		return short
	}
	return family
}

// buildWorkerID returns this host's worker id: its LAN IPv4 address with dots
// replaced by dashes. tarish-server keys miners on this id, and the supervisor
// rewrites the runtime config on every miner restart, including the ones a
// network failure triggers. So when no LAN address is visible right now (link
// down, or the default route runs through a VPN/TUN interface such as a
// 198.18.x fake-IP tunnel) it keeps prev, the id from the last runtime config,
// instead of renaming the miner after a throwaway address.
func buildWorkerID(prev string) string {
	if ip := outboundLANIP(); ip != "" {
		return strings.ReplaceAll(ip, ".", "-")
	}
	if usableWorkerID(prev) {
		return prev
	}
	if ip := interfaceLANIP(); ip != "" {
		return strings.ReplaceAll(ip, ".", "-")
	}
	return strings.ReplaceAll(getLocalIP(), ".", "-")
}

// usableWorkerID reports whether id names a real host address worth keeping:
// not a placeholder, loopback, link-local, or benchmark-range (TUN fake-IP).
func usableWorkerID(id string) bool {
	ip := net.ParseIP(strings.ReplaceAll(strings.TrimSpace(id), "-", ".")).To4()
	if ip == nil || ip.IsUnspecified() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	return !benchmarkNet.Contains(ip)
}

// benchmarkNet is 198.18.0.0/15, which TUN-mode proxies use for fake IPs.
var benchmarkNet = &net.IPNet{IP: net.IP{198, 18, 0, 0}, Mask: net.CIDRMask(15, 32)}

// previousWorkerID reads api.worker-id from an existing runtime config.
func previousWorkerID(runtimePath string) string {
	data, err := os.ReadFile(runtimePath)
	if err != nil {
		return ""
	}
	var raw struct {
		API struct {
			WorkerID string `json:"worker-id"`
		} `json:"api"`
	}
	if json.Unmarshal(data, &raw) != nil {
		return ""
	}
	return strings.TrimSpace(raw.API.WorkerID)
}

// outboundLANIP returns the source address of the default route when it is a
// private IPv4 address on a physical (non-VPN) interface, else "".
var outboundLANIP = func() string {
	conn, err := net.Dial("udp", "8.8.8.8:80")
	if err != nil {
		return ""
	}
	defer conn.Close()
	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		return ""
	}
	for _, c := range lanCandidates() {
		if c.Equal(addr.IP) {
			return c.String()
		}
	}
	return ""
}

// interfaceLANIP returns the first private IPv4 address on a physical
// (non-VPN) interface, else "".
var interfaceLANIP = func() string {
	if c := lanCandidates(); len(c) > 0 {
		return c[0].String()
	}
	return ""
}

// lanCandidates lists private IPv4 addresses on up, non-loopback, non-VPN
// interfaces.
func lanCandidates() []net.IP {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []net.IP
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || IsVPNInterface(iface.Name) {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipNet, ok := a.(*net.IPNet); ok {
				if ip := ipNet.IP.To4(); ip != nil && ip.IsPrivate() {
					out = append(out, ip)
				}
			}
		}
	}
	return out
}

// IsVPNInterface reports whether an interface name looks like a VPN or
// tunnel device.
func IsVPNInterface(name string) bool {
	for _, p := range []string{"tun", "tap", "utun", "wg", "tailscale", "nordlynx", "proton", "mullvad"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// getLocalIP returns the machine's preferred outbound IPv4 address.
func getLocalIP() string {
	// Preferred: determine the outbound IP via a UDP dial (no data is sent)
	conn, err := net.Dial("udp", "8.8.8.8:80")
	if err == nil {
		defer conn.Close()
		if addr, ok := conn.LocalAddr().(*net.UDPAddr); ok {
			return addr.IP.String()
		}
	}

	// Fallback: enumerate network interfaces
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return "unknown"
	}
	for _, addr := range addrs {
		if ipNet, ok := addr.(*net.IPNet); ok && !ipNet.IP.IsLoopback() {
			if ipNet.IP.To4() != nil {
				return ipNet.IP.String()
			}
		}
	}
	return "unknown"
}

// GetHTTPConfigFromRuntime reads port and access-token from the active config.
// It checks the runtime config first, then falls back to the system-selected config.
func GetHTTPConfigFromRuntime() (port int, accessToken string) {
	port = defaultHTTPPort
	accessToken = ""

	// Try runtime config first, then fall back to system-selected config
	data, err := os.ReadFile(GetRuntimeConfigPath())
	if err != nil {
		// Miner may have been started before runtime config was introduced,
		// or manually — fall back to the config that matches this system.
		if configPath, _, cfgErr := GetConfigForCurrentSystem(); cfgErr == nil {
			data, err = os.ReadFile(configPath)
		}
		if err != nil {
			return
		}
	}

	var raw map[string]interface{}
	if err := json.Unmarshal(data, &raw); err != nil {
		return
	}

	if httpSection, ok := raw["http"].(map[string]interface{}); ok {
		if p, ok := httpSection["port"].(float64); ok {
			port = int(p)
		}
		if t, ok := httpSection["access-token"].(string); ok {
			accessToken = t
		}
	}
	return
}
