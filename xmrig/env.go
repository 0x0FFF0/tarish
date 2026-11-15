package xmrig

import "strings"

// hwlocDarwinCPUKindsEnv works around hwloc 2.12.1 hanging in its darwin
// topology detection on Apple M6 / macOS 27. XMRig 6.26.0 bundles hwloc
// 2.12.1; using sysctl for CPU kind detection avoids the hang.
const hwlocDarwinCPUKindsEnv = "HWLOC_DARWIN_CPUKINDS_FROM_SYSCTL=1"

// xmrigEnv returns the environment for an xmrig child process. On macOS it
// enables sysctl-based CPU kind detection so hwloc does not spin during
// topology detection on newer Apple Silicon.
func xmrigEnv(base []string, goos string) []string {
	if goos != "darwin" {
		return base
	}
	for _, entry := range base {
		if strings.HasPrefix(entry, "HWLOC_DARWIN_CPUKINDS_FROM_SYSCTL=") {
			return base
		}
	}

	env := make([]string, len(base), len(base)+1)
	copy(env, base)
	return append(env, hwlocDarwinCPUKindsEnv)
}
