package cpu

import "testing"

func TestDetermineFamily(t *testing.T) {
	tests := []struct {
		model string
		want  string
	}{
		// Apple Silicon generations and variants.
		{"Apple M1", "apple_m1"},
		{"Apple M1 Pro", "apple_m1_pro"},
		{"Apple M1 Max", "apple_m1_max"},
		{"Apple M1 Ultra", "apple_m1_ultra"},
		{"Apple M2", "apple_m2"},
		{"Apple M2 Max", "apple_m2_max"},
		{"Apple M3", "apple_m3"},
		{"Apple M3 Pro", "apple_m3_pro"},
		{"Apple M3 Max", "apple_m3_max"},
		{"Apple M4", "apple_m4"},
		{"Apple M4 Pro", "apple_m4_pro"},
		{"Apple M4 Max", "apple_m4_max"},
		{"Apple M5", "apple_m5"},
		{"Apple M5 Pro", "apple_m5_pro"},
		{"Apple M5 Max", "apple_m5_max"},
		{"Apple M6", "apple_m6"},

		// Non-Apple CPUs must not be mistaken for M-series chips.
		{"Intel(R) Core(TM) i7-9750H CPU @ 2.60GHz", "intel_i7"},
		{"AMD Ryzen 9 5900X 12-Core Processor", "5900x"},
		{"AMD EPYC 7763 64-Core Processor", "amd_epyc"},
	}

	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			if got := determineFamily(normalizeModel(tt.model)); got != tt.want {
				t.Fatalf("determineFamily(%q) = %q, want %q", tt.model, got, tt.want)
			}
		})
	}
}
