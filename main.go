package main

import (
	"bufio"
	"embed"
	"fmt"
	"os"
	"strings"
	"time"

	"tarish/agent"
	"tarish/config"
	"tarish/cpu"
	"tarish/deps"
	"tarish/embedded"
	"tarish/install"
	"tarish/proxy"
	"tarish/service"
	"tarish/update"
	"tarish/xmrig"
)

//go:embed bin configs
var assets embed.FS

// Version is set at build time
var Version = "dev"

// agentWatchInterval is how often the miner supervisor checks that the agent
// daemon is still running.
const agentWatchInterval = time.Minute

func main() {
	// Initialize embedded assets
	embedded.Assets = assets

	// Set version for update package
	update.Version = Version
	update.AfterApply = func() {
		if err := agent.RestartDaemon(); err != nil {
			fmt.Printf("Warning: failed to restart agent after update: %v\n", err)
		}
	}

	if len(os.Args) < 2 {
		printHelp()
		os.Exit(0)
	}

	command := strings.ToLower(os.Args[1])

	switch command {
	case "_update-daemon":
		// Hidden internal command: runs the auto-update background loop.
		update.RunDaemon()
		return
	case "_agent-daemon":
		// Hidden internal command: runs the agent reporting loop.
		agent.Version = Version
		agent.RunDaemon()
		return
	case "_sync-assets":
		// Hidden internal command: refresh the share directory with this
		// binary's bundled xmrig binaries and configs. After an update the
		// caller execs the newly installed binary for this, because the
		// updating process only has the previous release's embedded assets.
		before := installedXmrigVersion()
		if err := embedded.SyncAssets(""); err != nil {
			fmt.Fprintf(os.Stderr, "asset sync failed: %v\n", err)
			os.Exit(1)
		}
		if after := installedXmrigVersion(); after != "" && after != before {
			// The miner supervisor reloads the binary from disk, so ask it to
			// restart only when the bundled xmrig version actually changed.
			if resp, err := proxy.DialControl("reconnect", 5*time.Second); err == nil && resp.OK {
				fmt.Printf("Restarted miner on xmrig %s\n", after)
			}
		}
		return
	case "_miner-daemon":
		if err := deps.Ensure("start", nil); err != nil {
			fmt.Printf("Dependency check failed: %v\n", err)
			os.Exit(1)
		}
		startAgentDaemonIfPossible()
		go superviseAgent()
		proxy.RunDaemon()
		return
	}

	if err := deps.Ensure(command, os.Args[2:]); err != nil {
		fmt.Printf("Dependency check failed: %v\n", err)
		os.Exit(1)
	}

	// If auto-update is enabled, apply updates opportunistically on any
	// operational command -- no cooldown.  The daemon handles periodic
	// background checks; this covers the case where the user runs a
	// command and an update happens to be available right now.
	switch command {
	case "start", "st", "status", "stop", "sp", "info":
		if config.IsAutoUpdateEnabled() {
			result := update.AutoUpdate()
			if result == update.AutoUpdateApplied || result == update.AutoUpdateNoChange {
				config.RecordCheck()
			}
		}
	}

	switch command {
	case "install", "i":
		handleInstall()
	case "uninstall", "un":
		handleUninstall()
	case "update", "u":
		handleUpdate()
	case "start", "st":
		handleStart()
	case "stop", "sp":
		handleStop()
	case "status":
		handleStatus()
	case "service":
		handleService()
	case "tls":
		handleTLS()
	case "proxy":
		handleProxy()
	case "server":
		handleServer()
	case "help", "h", "-h", "--help":
		printHelp()
	case "version", "v", "-v", "--version":
		printVersion()
	case "info":
		handleInfo()
	default:
		fmt.Printf("Unknown command: %s\n\n", command)
		printHelp()
		os.Exit(1)
	}
}

// installedXmrigVersion returns the newest xmrig version visible in the share
// directory, or "" when none is installed.
func installedXmrigVersion() string {
	info, err := xmrig.GetInstalledBinaryPath()
	if err != nil || info == nil {
		return ""
	}
	return info.Version
}

func handleInstall() {
	if err := install.Install(); err != nil {
		fmt.Printf("Error: %v\n", err)
		os.Exit(1)
	}
}

func handleUninstall() {
	fmt.Print("Are you sure you want to uninstall tarish? [y/N]: ")
	reader := bufio.NewReader(os.Stdin)
	response, _ := reader.ReadString('\n')
	response = strings.TrimSpace(strings.ToLower(response))

	if response != "y" && response != "yes" {
		fmt.Println("Uninstall cancelled")
		return
	}

	if err := install.Uninstall(); err != nil {
		fmt.Printf("Error: %v\n", err)
		os.Exit(1)
	}
}

func handleUpdate() {
	// Check for subcommands: tarish update <enable|disable|status>
	if len(os.Args) >= 3 {
		sub := strings.ToLower(os.Args[2])
		switch sub {
		case "enable":
			if err := config.SetAutoUpdate(true); err != nil {
				fmt.Printf("Error: %v\n", err)
				os.Exit(1)
			}
			fmt.Printf("Auto-update enabled (check every %dh)\n", config.DefaultCheckIntervalHrs)
			// Start daemon immediately so it begins checking
			if err := update.StartDaemon(); err != nil {
				fmt.Printf("Warning: failed to start auto-update daemon: %v\n", err)
			} else {
				fmt.Println("Auto-update daemon started")
			}
			return
		case "disable":
			update.StopDaemon()
			if err := config.SetAutoUpdate(false); err != nil {
				fmt.Printf("Error: %v\n", err)
				os.Exit(1)
			}
			fmt.Println("Auto-update disabled (daemon stopped)")
			return
		case "status":
			fmt.Printf("Auto-update: %s\n", config.FormatStatus())
			if _, running := update.IsDaemonRunning(); running {
				fmt.Println("Daemon:      running")
			} else if config.IsAutoUpdateEnabled() {
				fmt.Println("Daemon:      not running (will start on next 'tarish start')")
			}
			avail, latest, err := update.CheckForUpdates()
			if err == nil && avail {
				fmt.Printf("Update available: %s -> %s\n", update.GetCurrentVersion(), latest)
			} else if err == nil {
				fmt.Println("You are running the latest version")
			}
			return
		}
	}

	// Default: perform manual update
	if err := update.Update(); err != nil {
		fmt.Printf("Error: %v\n", err)
		os.Exit(1)
	}
	if err := agent.RestartDaemon(); err != nil {
		fmt.Printf("Warning: failed to restart agent: %v\n", err)
	} else {
		fmt.Println("Agent daemon restarted with the current binary")
	}
}

func handleStart() {
	// Check for --force flag
	force := false
	for _, arg := range os.Args[2:] {
		if arg == "--force" || arg == "-f" {
			force = true
			break
		}
	}

	if pid, running := proxy.IsSupervisorRunning(); running && !force {
		fmt.Printf("tarish is already running (supervisor PID: %d)\n", pid)
		fmt.Print("Kill and restart? [y/N]: ")
		reader := bufio.NewReader(os.Stdin)
		response, _ := reader.ReadString('\n')
		response = strings.TrimSpace(strings.ToLower(response))

		if response != "y" && response != "yes" {
			fmt.Println("Start cancelled")
			return
		}
		force = true
	}

	fmt.Println("Starting tarish supervisor...")
	if err := proxy.StartAndWait(force, 0); err != nil {
		fmt.Printf("Error: %v\n", err)
		os.Exit(1)
	}

	// Start agent reporting daemon
	startAgentDaemonIfPossible()

	// Start auto-update daemon if enabled
	if config.IsAutoUpdateEnabled() {
		if err := update.StartDaemon(); err != nil {
			fmt.Printf("Warning: failed to start auto-update daemon: %v\n", err)
		} else {
			fmt.Println("Auto-update daemon started")
		}
	}
}

func handleStop() {
	update.StopDaemon()

	// Stop the supervisor before the agent: it restarts an agent it finds
	// missing, so stopping the agent first could bring it straight back.
	err := proxy.StopSupervisor()
	agent.StopDaemon()
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		os.Exit(1)
	}
	if err := xmrig.Stop(); err != nil {
		fmt.Printf("Error: %v\n", err)
		os.Exit(1)
	}
}

func handleStatus() {
	// ANSI color codes
	cyan := "\033[36m"
	yellow := "\033[33m"
	green := "\033[32m"
	red := "\033[31m"
	gray := "\033[90m"
	bold := "\033[1m"
	reset := "\033[0m"

	status, err := xmrig.Status()
	if err != nil {
		fmt.Printf("%sError: %v%s\n", red, err, reset)
		os.Exit(1)
	}

	fmt.Printf("\n%s%s=== Tarish Status ===%s\n\n", bold, cyan, reset)
	fmt.Print(status.FormatStatus())

	// Show service status
	serviceStatus := service.GetServiceStatus()
	serviceColor := green
	serviceHint := ""
	if strings.Contains(strings.ToLower(serviceStatus), "disabled") ||
		strings.Contains(strings.ToLower(serviceStatus), "not") {
		serviceColor = red
		serviceHint = fmt.Sprintf(" %s(run 'sudo tarish service enable')%s", gray, reset)
	}
	fmt.Printf("\n  %sAuto-start:       %s%s%s%s%s\n",
		yellow, reset, serviceColor, serviceStatus, reset, serviceHint)

	// Show auto-update status
	autoUpdateLabel := config.FormatStatus()
	autoUpdateColor := red
	autoUpdateHint := fmt.Sprintf(" %s(run 'tarish update enable')%s", gray, reset)
	if config.IsAutoUpdateEnabled() {
		autoUpdateColor = green
		autoUpdateHint = ""
	}
	fmt.Printf("  %sAuto-update:      %s%s%s%s%s\n",
		yellow, reset, autoUpdateColor, autoUpdateLabel, reset, autoUpdateHint)

	// Show server communication status
	serverLabel := config.FormatServerStatus()
	serverColor := red
	serverHint := fmt.Sprintf(" %s(run 'tarish server enable')%s", gray, reset)
	if config.IsServerEnabled() {
		serverColor = green
		serverHint = ""
		if config.GetServerURL() == "" {
			serverColor = yellow
			serverLabel = "enabled (no URL configured)"
			serverHint = fmt.Sprintf(" %s(run 'tarish server set <url>')%s", gray, reset)
		}
	}
	fmt.Printf("  %sServer Comm:      %s%s%s%s%s\n",
		yellow, reset, serverColor, serverLabel, reset, serverHint)

	// Show agent daemon status
	if pid, running := agent.IsDaemonRunning(); running {
		fmt.Printf("  %sAgent:            %s%s%srunning (pid %d)%s\n",
			yellow, reset, bold, green, pid, reset)
	} else {
		agentHint := ""
		if !config.IsServerEnabled() {
			agentHint = fmt.Sprintf(" %s(server communication disabled)%s", gray, reset)
		} else if config.GetServerURL() == "" {
			agentHint = fmt.Sprintf(" %s(run 'tarish server set <url>' first)%s", gray, reset)
		} else {
			agentHint = fmt.Sprintf(" %s(will start on next 'tarish start')%s", gray, reset)
		}
		fmt.Printf("  %sAgent:            %s%snot running%s%s\n",
			yellow, reset, red, reset, agentHint)
	}

	// Show TLS xmrig-proxy status
	tlsLabel := config.FormatTLSStatus()
	tlsColor := red
	tlsHint := fmt.Sprintf(" %s(run 'tarish tls enable')%s", gray, reset)
	if config.IsTLSXmrigProxyEnabled() {
		tlsColor = green
		tlsHint = ""
	}
	fmt.Printf("  %sTLS xmrig-proxy:  %s%s%s%s%s\n",
		yellow, reset, tlsColor, tlsLabel, reset, tlsHint)

	// Check for available updates (non-blocking, best-effort).
	// If auto-update is enabled the update was already applied above, so
	// the in-memory Version will match and this won't trigger.  The banner
	// only appears when auto-update is off or the update failed to apply.
	if avail, latest, err := update.CheckForUpdates(); err == nil && avail {
		if config.IsAutoUpdateEnabled() {
			// Auto-update is on but the update wasn't applied (download/replace failed).
			fmt.Printf("\n  %s%s! Update available: %s -> %s%s  %s(auto-update failed, run 'tarish update' manually)%s\n",
				bold, yellow, update.GetCurrentVersion(), latest, reset, gray, reset)
		} else {
			fmt.Printf("\n  %s%s! Update available: %s -> %s%s  %s(run 'tarish update')%s\n",
				bold, yellow, update.GetCurrentVersion(), latest, reset, gray, reset)
		}
	}

	fmt.Println()
}

func startAgentDaemonIfPossible() {
	if err := agent.RestartDaemon(); err != nil {
		fmt.Printf("Warning: failed to start agent daemon: %v\n", err)
	}
}

// superviseAgent runs inside the miner supervisor and restarts the agent
// daemon whenever it isn't running. Without it, an agent that exits leaves
// xmrig mining while the host drops off the dashboard until the next start.
func superviseAgent() {
	for range time.Tick(agentWatchInterval) {
		started, err := agent.EnsureDaemon()
		if err != nil {
			fmt.Printf("[supervisor] failed to restart agent daemon: %v\n", err)
		} else if started {
			fmt.Println("[supervisor] agent daemon was not running, restarted it")
		}
	}
}

func handleService() {
	if len(os.Args) < 3 {
		fmt.Println("Usage: tarish service <enable|disable|status>")
		os.Exit(1)
	}

	subcommand := strings.ToLower(os.Args[2])

	switch subcommand {
	case "enable":
		if err := service.Enable(); err != nil {
			fmt.Printf("Error: %v\n", err)
			os.Exit(1)
		}
	case "disable", "stop":
		if err := service.Disable(); err != nil {
			fmt.Printf("Error: %v\n", err)
			os.Exit(1)
		}
	case "status":
		enabled, err := service.IsEnabled()
		if err != nil {
			fmt.Printf("Error: %v\n", err)
			os.Exit(1)
		}
		if enabled {
			fmt.Println("Auto-start service is enabled")
		} else {
			fmt.Println("Auto-start service is disabled")
		}
	default:
		fmt.Printf("Unknown service command: %s\n", subcommand)
		fmt.Println("Usage: tarish service <enable|disable|status>")
		os.Exit(1)
	}
}

func handleTLS() {
	if len(os.Args) < 3 {
		fmt.Printf("TLS xmrig-proxy: %s\n", config.FormatTLSStatus())
		fmt.Println("\nUsage: tarish tls <enable|disable|status>")
		return
	}

	sub := strings.ToLower(os.Args[2])
	switch sub {
	case "enable":
		if err := config.SetTLSXmrigProxy(true); err != nil {
			fmt.Printf("Error: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("TLS xmrig-proxy enabled (stratum+ssl on port 2083)")
		fmt.Println("  Non-TLS fallback on port 3333 will be used if TLS fails")
		fmt.Println("  Restart mining for changes to take effect: tarish start --force")
	case "disable":
		if err := config.TLSDisableAllowed(); err != nil {
			fmt.Printf("Error: %v\n", err)
			os.Exit(1)
		}
		if err := config.SetTLSXmrigProxy(false); err != nil {
			fmt.Printf("Error: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("TLS xmrig-proxy disabled (plain stratum on port 3333)")
		fmt.Println("  Restart mining for changes to take effect: tarish start --force")
	case "status":
		fmt.Printf("TLS xmrig-proxy: %s\n", config.FormatTLSStatus())
	default:
		fmt.Printf("Unknown tls command: %s\n", sub)
		fmt.Println("Usage: tarish tls <enable|disable|status>")
		os.Exit(1)
	}
}

func handleProxy() {
	if err := proxy.Handle(os.Args[2:]); err != nil {
		fmt.Printf("Error: %s\n", proxy.ErrorCode(err))
		os.Exit(1)
	}
}

func handleServer() {
	if len(os.Args) < 3 {
		printServerConfigStatus()
		fmt.Println("\nUsage: tarish server <set|agent-key|access-client-id|access-client-secret|enable|disable|status|proxy>")
		fmt.Println("  tarish server set <url>                    Set server URL")
		fmt.Println("  tarish server agent-key <key>              Set agent key for server auth")
		fmt.Println("  tarish server access-client-id <id>        Set Cloudflare Access client ID")
		fmt.Println("  tarish server access-client-secret <secret> Set Cloudflare Access client secret")
		fmt.Println("  tarish server enable                       Enable miner communication to tarish-server")
		fmt.Println("  tarish server disable                      Disable miner communication but keep keys")
		fmt.Println("  tarish server proxy <enable|disable|test>   Configure or check Agent Snell routing")
		fmt.Println("  tarish server status                       Show server config")
		return
	}

	sub := strings.ToLower(os.Args[2])
	switch sub {
	case "set":
		if len(os.Args) < 4 {
			fmt.Println("Usage: tarish server set <url>")
			os.Exit(1)
		}
		url := os.Args[3]
		if err := config.SetServerURL(url); err != nil {
			fmt.Printf("Error: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Server URL set to: %s\n", url)
		if config.IsServerEnabled() {
			startAgentDaemonIfPossible()
		}
	case "agent-key", "key":
		if len(os.Args) < 4 {
			fmt.Println("Usage: tarish server agent-key <key>")
			os.Exit(1)
		}
		key := os.Args[3]
		if err := config.SetServerAgentKey(key); err != nil {
			fmt.Printf("Error: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("Agent key set")
	case "access-client-id":
		if len(os.Args) < 4 {
			fmt.Println("Usage: tarish server access-client-id <id>")
			os.Exit(1)
		}
		id := os.Args[3]
		if err := config.SetServerAccessClientID(id); err != nil {
			fmt.Printf("Error: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("Cloudflare Access client ID set")
	case "access-client-secret":
		if len(os.Args) < 4 {
			fmt.Println("Usage: tarish server access-client-secret <secret>")
			os.Exit(1)
		}
		secret := os.Args[3]
		if err := config.SetServerAccessClientSecret(secret); err != nil {
			fmt.Printf("Error: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("Cloudflare Access client secret set")
	case "enable":
		if err := config.SetServerEnabled(true); err != nil {
			fmt.Printf("Error: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("Server communication enabled")
		if config.GetServerURL() == "" {
			fmt.Println("Set a server URL with: tarish server set <url>")
			return
		}
		startAgentDaemonIfPossible()
	case "disable":
		if err := config.SetServerEnabled(false); err != nil {
			fmt.Printf("Error: %v\n", err)
			os.Exit(1)
		}
		agent.StopDaemon()
		fmt.Println("Server communication disabled (stored URL and keys kept)")
	case "proxy":
		handleServerProxy(os.Args[3:])
	case "status":
		printServerConfigStatus()
	default:
		fmt.Printf("Unknown server command: %s\n", sub)
		os.Exit(1)
	}
}

func handleServerProxy(args []string) {
	if len(args) != 1 {
		fmt.Println("Usage: tarish server proxy <enable|disable|test>")
		os.Exit(1)
	}
	var err error
	switch args[0] {
	case "enable", "disable":
		err = config.SetServerProxyEnabled(args[0] == "enable")
		if err == nil {
			fmt.Println("Agent Snell proxy", args[0]+"d")
		}
	case "test":
		err = agent.CheckServer(os.Stdout)
	default:
		err = fmt.Errorf("usage: tarish server proxy <enable|disable|test>")
	}
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		os.Exit(1)
	}
}

func maskSecret(value string) string {
	if len(value) <= 6 {
		return "***"
	}
	return value[:3] + "..." + value[len(value)-3:]
}

func printServerConfigStatus() {
	serverStatus := config.FormatServerStatus()
	if config.IsServerEnabled() && config.GetServerURL() == "" {
		serverStatus = "enabled (no URL configured)"
	}
	fmt.Printf("Communication: %s\n", serverStatus)
	fmt.Printf("Agent Snell proxy: %t\n", config.IsServerProxyEnabled())

	url := config.GetServerURL()
	key := config.GetServerAgentKey()
	accessClientID := config.GetServerAccessClientID()
	accessClientSecret := config.GetServerAccessClientSecret()

	if url == "" {
		fmt.Println("Server URL: (not configured)")
	} else {
		fmt.Printf("Server URL: %s\n", url)
	}
	if key == "" {
		fmt.Println("Agent Key:  (not set)")
	} else {
		fmt.Printf("Agent Key:  %s\n", maskSecret(key))
	}
	if accessClientID == "" {
		fmt.Println("Access ID:  (not set)")
	} else {
		fmt.Printf("Access ID:  %s\n", maskSecret(accessClientID))
	}
	if accessClientSecret == "" {
		fmt.Println("Access Secret: (not set)")
	} else {
		fmt.Printf("Access Secret: %s\n", maskSecret(accessClientSecret))
	}
}

func handleInfo() {
	// Print system info
	fmt.Println("=== System Information ===")
	fmt.Println()

	cpuInfo, err := cpu.Detect()
	if err != nil {
		fmt.Printf("Error detecting CPU: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("CPU Model:  %s\n", cpuInfo.RawModel)
	fmt.Printf("CPU Family: %s\n", cpuInfo.Family)
	fmt.Printf("Cores:      %d\n", cpuInfo.Cores)
	fmt.Printf("OS/Arch:    %s/%s\n", cpuInfo.OS, cpuInfo.Arch)
	fmt.Println()

	// Show expected config
	configsPath := xmrig.GetInstalledConfigPath()
	configPath, err := xmrig.SelectConfig(cpuInfo, configsPath)
	if err != nil {
		fmt.Printf("Config:     (no matching config found)\n")
	} else {
		fmt.Printf("Config:     %s\n", configPath)
	}

	// Show xmrig binary
	binaryInfo, err := xmrig.GetInstalledBinaryPath()
	if err != nil {
		fmt.Printf("XMRig:      (not found)\n")
	} else {
		fmt.Printf("XMRig:      %s (v%s)\n", binaryInfo.Path, binaryInfo.Version)
	}

	// Show installation status
	fmt.Println()
	if install.IsInstalled() {
		fmt.Printf("Installed:  %s\n", install.GetInstallPath())
	} else {
		fmt.Println("Installed:  No (run 'tarish install' to install)")
	}

	// Show available configs
	fmt.Println()
	fmt.Println("Available configs:")
	configs, err := xmrig.ListAvailableConfigs()
	if err != nil {
		fmt.Println("  (none found)")
	} else {
		for _, c := range configs {
			fmt.Printf("  - %s\n", c)
		}
	}
}

func printHelp() {
	// ANSI color codes
	cyan := "\033[36m"
	yellow := "\033[33m"
	green := "\033[32m"
	gray := "\033[90m"
	bold := "\033[1m"
	reset := "\033[0m"

	fmt.Printf(`
%s%starish%s - XMRig Wrapper for Easy Mining

%sUSAGE:%s
    tarish <command> [options]

%sCOMMANDS:%s
    %sinstall, i%s       Install tarish to /usr/local/bin
    %suninstall, un%s    Uninstall tarish from the system
    %supdate, u%s        Update tarish to latest version
    %supdate enable%s    Enable auto-update on start
    %supdate disable%s   Disable auto-update
    %supdate status%s    Show auto-update status

    %sstart, st%s        Start mining with auto-detected config
                     %sUse --force to kill existing process%s
    %sstop, sp%s         Stop all xmrig processes
    %sstatus%s           Show mining status and statistics

    %sservice enable%s   Enable auto-start on boot
    %sservice disable%s  Disable auto-start on boot
    %sservice status%s   Show auto-start status

    %stls%s              Show TLS xmrig-proxy status
    %stls enable%s       Enable TLS to xmrig-proxy (default)
    %stls disable%s      Disable TLS, use plain stratum

    %sproxy configure%s  Set subscription URL (hidden input)
    %sproxy configure --stdin%s  Load Surge/mihomo document from stdin
    proxy local-nodes --stdin      Import supplemental local nodes
    %sproxy enable%s     Enable Snell proxy mode
    %sproxy disable%s    Disable proxy mode
    %sproxy status%s     Show redacted proxy status
    %sproxy refresh%s    Refresh subscription
    %sproxy test%s       Probe stored nodes (safe codes only)

    %sserver set <url>%s                 Set dashboard server URL
    server enable                   Enable miner/server communication
    server disable                  Disable miner/server communication
    %sserver agent-key <key>%s           Set agent key for server auth
    %sserver access-client-id <id>%s     Set Cloudflare Access client ID
    %sserver access-client-secret <sec>%s Set Cloudflare Access client secret
    server proxy <enable|disable|test>  Configure or check Agent Snell routing
    %sserver status%s                    Show dashboard server config

    %sinfo%s             Show system and configuration info
    %shelp, h%s          Show this help message
    %sversion, v%s       Show version information

%sEXAMPLES:%s
    %starish start%s           Start mining
    %starish start --force%s   Force restart mining
    %starish stop%s            Stop mining
    %starish status%s          Check mining status
    
    %ssudo tarish install%s    Install to system
    %ssudo tarish service enable%s   Enable auto-start

%sFor more information, visit: https://file.aooo.nl/tarish/%s
`,
		bold, cyan, reset,
		yellow, reset,
		yellow, reset,
		green, reset,
		green, reset,
		green, reset,
		green, reset,
		green, reset,
		green, reset,
		green, reset,
		gray, reset,
		green, reset,
		green, reset,
		green, reset,
		green, reset,
		green, reset,
		green, reset,
		green, reset,
		green, reset,
		green, reset,
		green, reset,
		green, reset,
		green, reset,
		green, reset,
		green, reset,
		green, reset,
		green, reset,
		green, reset,
		green, reset,
		green, reset,
		green, reset,
		green, reset,
		green, reset,
		green, reset,
		yellow, reset,
		cyan, reset,
		cyan, reset,
		cyan, reset,
		cyan, reset,
		cyan, reset,
		cyan, reset,
		gray, reset,
	)
}

func printVersion() {
	fmt.Printf("tarish version %s\n", Version)
}
