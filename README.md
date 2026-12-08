# Tarish - XMRig Wrapper for Easy Mining

Tarish is a user-friendly wrapper for XMRig that simplifies cryptocurrency mining on macOS and Linux systems. It provides automatic CPU detection, configuration management, and 24/7 operation support with built-in sleep prevention.

## Features

- 🚀 **Easy Setup**: One-command installation and configuration
- 🔍 **Auto CPU Detection**: Automatically detects your CPU and selects optimal settings
- 📦 **Embedded Binaries**: XMRig binaries and configs included - no separate downloads needed
- 🔧 **Configuration Management**: Pre-configured profiles for popular CPUs (M1, M2, M3, M4, Ryzen, etc.)
- 🚫 **Zero Donation**: Completely donation-free mining
- 🌙 **Sleep Prevention**: Automatic system wake-lock for 24/7 operation
- 🔄 **Auto-start**: Optional service installation for automatic startup on boot
- 📊 **Status Monitoring**: Real-time hashrate and pool statistics
- 🔒 **Safe Process Management**: Clean process handling with PID tracking

## Supported Systems

### macOS
- Apple Silicon: M1, M1 Pro, M2 Max, M3, M3 Pro, M3 Max, M4, M4 Pro
- Intel: macOS 10.13+

### Linux
- x86_64: Ubuntu, Debian, Fedora, CentOS, Arch, etc.
- ARM64: Raspberry Pi, ARM servers

Building the client from source needs Go 1.24.0 or newer with `CGO_ENABLED=0`.
The server module is separate and still uses CGO for sqlite.

## Quick Start

### Installation

```bash
# Clone or download tarish
git clone https://github.com/yourusername/tarish.git
cd tarish

# Install to system (requires sudo)
sudo ./tarish install

# Or install to user directory (no sudo needed)
./tarish install
```

### Automatic Dependency Bootstrap

Tarish now checks runtime dependencies before `tarish install`, `tarish start`, and `tarish service enable`.

#### Linux
- Installs `libhwloc15` and `hwloc` with `apt-get` when they are missing
- Tries to install `msr-tools`, download `/usr/local/bin/randomx_boost.sh`, and manage `xmrig-msr.service`
- Continues without `xmrig-msr` when MSR tuning cannot be applied, which is common in containers that block MSR writes

#### macOS
- Verifies the built-in `caffeinate` dependency used for sleep prevention
- Uses Homebrew to install `hwloc` when Homebrew is available and `hwloc` is missing
- Skips `msr-tools` and `randomx_boost.sh` because that Linux MSR tuning path does not exist on macOS

### Basic Usage

```bash
# Start mining (auto-detects CPU and config)
tarish start

# Check mining status
tarish status

# Stop mining
tarish stop
```

### Optional Snell proxy (v1.1.0)

Proxy mode is off until you configure a subscription and enable it. XMRig still
connects to the real xmrig-proxy host with the existing TLS pin. Tarish only
adds a loopback SOCKS5 CONNECT frontend and an embedded OpenSnell client.

```bash
# Interactive URL (not echoed)
tarish proxy configure

# Or paste a Surge / mihomo document
tarish proxy configure --stdin < nodes.yaml

tarish proxy enable
tarish proxy status
tarish proxy refresh
tarish proxy test
tarish proxy disable
```

In local mode, `tarish proxy local-nodes --stdin < nodes.conf` replaces the
supplemental local node list and keeps the configured subscription. The list can
contain Surge or mihomo definitions. Local nodes support v4/v5/v6 TCP and stay
eligible when a subscription expires. Snell v6 uses default encryption mode.
TCP Fast Open and Snell connection reuse remain disabled.

To route the agent's HTTPS reports, configuration polls and acknowledgements
through the same effective node list, run `tarish server proxy enable`.
`tarish server proxy test` checks the read-only agent API and prints the selected
route. When the Snell TLS connection cannot be established within its dial budget,
the agent tries the direct route. Use `tarish server proxy disable` to select the
direct route for all agent traffic.

`status` and `test` print node IDs, counts, cache age, and route state
(`proxied`, `direct-fallback`, `waiting`, `disabled`). They never print
node names, addresses, PSKs, or the subscription URL.

If every Snell node fails, mining falls back to a direct TLS connection to
the same pinned pool. There is no plaintext pool in proxy mode. Disable
proxy before `tarish tls disable`.

A built-in seed Snell node is compiled in. Direct HTTPS subscription fetches
still go out first. If that path is blocked, tarish retries the same HTTPS
GET through the seed node, then keeps that node as a route fallback so
mining can start before a full list arrives. Status output still omits
addresses and PSKs.

Subscription files live in the owner-only tree under
`~/.local/share/tarish/private` (0700/0600). Auto-update still applies on
the next controlled restart, not mid-session.

Rollback: `tarish proxy disable` restores non-proxy pool behavior after a
controlled reconnect. Downgrading the binary needs a stop, restore of the
old service unit, then start of the old build.

### Auto-start on Boot

```bash
# Enable auto-start service (requires sudo on Linux)
sudo tarish service enable

# Check service status
tarish service status

# Disable auto-start
sudo tarish service disable
```

## Sleep Prevention

Tarish automatically prevents your system from sleeping during mining operations to ensure 24/7 uptime.

### How It Works

#### macOS
Uses the built-in `caffeinate` command to prevent:
- System idle sleep
- Display sleep
- Disk idle sleep

#### Linux
Uses `systemd-inhibit` (modern systems) or fallback methods to prevent:
- System idle sleep
- Suspend/hibernate
- Lid-close sleep

### Status

Check if sleep prevention is active:

```bash
tarish status
```

Output will show:
```
Sleep Prevention: ACTIVE ✓
```

### Manual Testing

#### macOS
```bash
# View active power assertions
pmset -g assertions | grep PreventUserIdleSystemSleep

# Check caffeinate process
ps aux | grep caffeinate
```

#### Linux
```bash
# List active sleep inhibitors
systemd-inhibit --list

# Check for tarish inhibitor
systemd-inhibit --list | grep tarish
```

## Commands

### Core Commands

| Command | Alias | Description |
|---------|-------|-------------|
| `install` | `i` | Install tarish to system |
| `uninstall` | `un` | Remove tarish from system |
| `update` | `u` | Update to latest version (also syncs bundled xmrig and configs) |
| `start` | `st` | Start mining |
| `stop` | `sp` | Stop mining |
| `status` | - | Show mining status |
| `info` | - | Show system information |

### Service Commands

| Command | Description |
|---------|-------------|
| `service enable` | Enable auto-start on boot |
| `service disable` | Disable auto-start |
| `service status` | Check auto-start status |

### Options

| Option | Description |
|--------|-------------|
| `--force` or `-f` | Kill existing process and restart |

## CPU Configurations

Tarish includes optimized configurations for popular CPUs:

### Apple Silicon
- M1 (`m1.json`)
- M1 Pro (`m1pro.json`)
- M2 Max (`m2max.json`)
- M3 (`m3.json`)
- M3 Pro (`m3pro.json`)
- M3 Max (`m3max.json`)
- M4 (`m4.json`)
- M4 Pro (`m4pro.json`)
- M5 (`m5.json`)
- M5 Pro (`m5pro.json`)
- M5 Max (`m5max.json`)
- M6 (`m6.json`)

### AMD Ryzen
- Ryzen 9 5900X (`5900x.json`)
- Ryzen 9 7950X (`7950x.json`)
- Ryzen 9 9950X (`9950x.json`)

## Examples

### Start Mining

```bash
# Basic start (auto-detect CPU)
tarish start

# Force restart if already running
tarish start --force
```

### Check Status

```bash
tarish status
```

Output example:
```
=== Tarish Status ===

Status: RUNNING (PID: 12345)
Version: 6.27.0
Uptime: 2h 15m
Hashrate: 8234.56 H/s (10s) | 8156.78 H/s (60s) | 8456.90 H/s (max)
Pool: pool.supportxmr.com:443
Wallet: 4AdUndXH...
Donate Level: 0%
Sleep Prevention: ACTIVE ✓

Auto-start: enabled
```

### System Info

```bash
tarish info
```

Output example:
```
=== System Information ===

CPU Model:  Apple M3 Max
CPU Family: apple_m3_max
Cores:      16
OS/Arch:    darwin/arm64

Config:     /usr/local/share/tarish/configs/m3max.json
XMRig:      /usr/local/share/tarish/bin/6.27.0/xmrig_macos_arm64 (v6.27.0)

Installed:  /usr/local/bin/tarish

Available configs:
  - m1.json
  - m1pro.json
  - m2max.json
  - m3.json
  - m3max.json
  - m3pro.json
  - m4.json
  - m4pro.json
  - m5.json
  - m5max.json
  - m5pro.json
  - m6.json
  - 5900x.json
  - 7950x.json
  - 9950x.json
```

## Installation Locations

### System Installation (with sudo)
- Binary: `/usr/local/bin/tarish`
- Data: `/usr/local/share/tarish/`
- Configs: `/usr/local/share/tarish/configs/`
- Logs: `/usr/local/share/tarish/log/`
- Service: 
  - macOS: `/Library/LaunchDaemons/com.tarish.plist`
  - Linux: `/etc/systemd/system/tarish.service`

### User Installation (without sudo)
- Binary: `~/.local/bin/tarish`
- Data: `~/.local/share/tarish/`
- Configs: `~/.local/share/tarish/configs/`
- Logs: `~/.local/share/tarish/log/`
- Service:
  - macOS: `~/Library/LaunchAgents/com.tarish.plist`
  - Linux: User must use system installation for auto-start

## Building from Source

### Prerequisites
- Go 1.21 or later

### Build

```bash
# Clone repository
git clone https://github.com/yourusername/tarish.git
cd tarish

# Build for current platform
go build -o tarish

# Or use the build script
./build.sh
```

### Cross-compilation

```bash
# Build for Linux AMD64
GOOS=linux GOARCH=amd64 go build -o tarish_linux_amd64

# Build for macOS ARM64 (Apple Silicon)
GOOS=darwin GOARCH=arm64 go build -o tarish_macos_arm64

# Build for Linux ARM64
GOOS=linux GOARCH=arm64 go build -o tarish_linux_arm64
```

### Release Sync

`build.sh` writes the client-facing release assets to `dist/` and `version`. Use `deploy.sh` to sync only those release files instead of rsyncing the full repository.

```bash
# Build and deploy to the default NAS target
./deploy.sh

# Preview the rsync changes without uploading anything
./deploy.sh --dry-run

# Reuse existing dist/ and version without rebuilding
./deploy.sh --no-build

# Override the target for another host/path
./deploy.sh --target user@host:/path/to/tarish
```

By default `deploy.sh` syncs:
- `dist/` with `--delete` so stale binaries are removed remotely
- `version`
- `install.sh`

You can also override the default target with `TARISH_DEPLOY_TARGET`.

### Official Release

Use `release.sh` when you want a clean client-facing version instead of a `-dirty` development build.

```bash
./release.sh --version v1.0.7
```

`release.sh` enforces:
- an explicit release version
- a clean git working tree
- build first, then deploy to the same release target

If the tree is dirty, the release is blocked until you commit or stash the changes.

## Troubleshooting

### Mining doesn't start
1. Check if tarish is installed: `which tarish`
2. Check CPU detection: `tarish info`
3. Verify config exists for your CPU
4. Check logs: `cat /usr/local/share/tarish/log/xmrig.log`

### Sleep prevention not working
**macOS:**
```bash
# Check if caffeinate is running
ps aux | grep caffeinate

# Verify power assertions
pmset -g assertions
```

**Linux:**
```bash
# Check systemd-inhibit
systemd-inhibit --list

# If not available, install systemd
sudo apt install systemd  # Debian/Ubuntu
sudo yum install systemd  # RHEL/CentOS
```

### Service won't start on boot

**macOS:**
```bash
# Check service status
launchctl list | grep tarish

# Manually load service
sudo launchctl load -w /Library/LaunchDaemons/com.tarish.plist
```

**Linux:**
```bash
# Check service status
sudo systemctl status tarish

# View logs
sudo journalctl -u tarish

# Manually enable
sudo systemctl enable tarish
sudo systemctl start tarish
```

### Permission denied errors
- Ensure tarish binary is executable: `chmod +x tarish`
- For system installation, use sudo: `sudo tarish install`
- Check log file permissions: `ls -l /usr/local/share/tarish/log/`

## Architecture

```
tarish/
├── main.go              # CLI entry point
├── cpu/                 # CPU detection logic
│   └── detect.go
├── xmrig/              # XMRig process management
│   ├── binary.go       # Binary path resolution
│   ├── config.go       # Configuration selection
│   └── process.go      # Process lifecycle
├── antisleep/          # Sleep prevention
│   ├── antisleep.go    # Cross-platform implementation
│   └── README.md       # Detailed documentation
├── service/            # Auto-start service
│   └── service.go
├── install/            # Installation logic
│   └── install.go
├── update/             # Self-update functionality
│   └── update.go
└── embedded/           # Embedded assets
    └── assets.go
```

## Security Considerations

1. **No Network Access During Build**: XMRig binaries are embedded in the repository
2. **PID Files**: Process tracking uses PID files with appropriate permissions
3. **Log Files**: Logs are world-readable but only writable by the process owner
4. **Service Installation**: Requires sudo/root for system-level auto-start
5. **Sleep Prevention**: Uses OS-native APIs, no privileged access required

## FAQ

**Q: Is this mining software legal?**
A: Yes, cryptocurrency mining is legal in most jurisdictions when done on your own hardware. Always check local regulations.

**Q: Will this damage my computer?**
A: No. XMRig is designed to use CPU resources safely. However, extended high-load operation may increase wear on cooling systems.

**Q: Can I use this on a laptop?**
A: Yes, but be aware of increased heat generation and battery drain. Sleep prevention works on AC power but may be limited on battery.

**Q: How do I change the mining pool or wallet?**
A: Edit the config file in `/usr/local/share/tarish/configs/` and restart mining.

**Q: Does this support GPU mining?**
A: No, Tarish only supports CPU mining via XMRig.

**Q: Why is donate level 0%?**
A: This is a donate-free fork of XMRig. We believe in giving miners full control of their hashrate.

## Contributing

Contributions are welcome! Please:
1. Fork the repository
2. Create a feature branch
3. Make your changes
4. Add tests if applicable
5. Submit a pull request

## License

This project uses XMRig which is licensed under GPL-3.0. See XMRig's license for details.

## Credits

- XMRig: The underlying mining software
- CPU Detection: Based on CPUID and system info APIs
- Sleep Prevention: Uses OS-native power management APIs

## Support

For issues, questions, or feature requests:
- Open an issue on GitHub
- Check existing documentation in the `/antisleep/` directory
- Review the troubleshooting section above

---

**Happy Mining! 🚀**
