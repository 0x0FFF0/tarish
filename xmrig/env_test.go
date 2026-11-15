package xmrig

import "testing"

func TestXmrigEnvDarwinAddsHwlocWorkaround(t *testing.T) {
	base := []string{"PATH=/usr/bin"}
	got := xmrigEnv(base, "darwin")
	if len(got) != 2 || got[1] != hwlocDarwinCPUKindsEnv {
		t.Fatalf("xmrigEnv(darwin) = %v, want %q appended", got, hwlocDarwinCPUKindsEnv)
	}
}

func TestXmrigEnvDarwinKeepsExistingValue(t *testing.T) {
	base := []string{"HWLOC_DARWIN_CPUKINDS_FROM_SYSCTL=0"}
	got := xmrigEnv(base, "darwin")
	if len(got) != 1 || got[0] != base[0] {
		t.Fatalf("xmrigEnv(darwin) = %v, want existing value preserved", got)
	}
}

func TestXmrigEnvNonDarwinUnchanged(t *testing.T) {
	base := []string{"PATH=/usr/bin"}
	got := xmrigEnv(base, "linux")
	if len(got) != 1 || got[0] != base[0] {
		t.Fatalf("xmrigEnv(linux) = %v, want unchanged", got)
	}
}
