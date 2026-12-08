/*
 * This file is part of opensnell.
 * SPDX-License-Identifier: GPL-3.0-or-later
 *
 * Snell v6.0.0b3 `mode` selector. b3 added a per-deployment encryption mode that
 * must match between client and server:
 *
 *   - ModeDefault   — obfuscation + AES (the shaped v6 wire; see v6.go).
 *   - ModeUnshaped  — AES only, no obfuscation (~10% faster; see v6_unshaped.go).
 *   - ModeUnsafeRaw — no encryption and no obfuscation, cleartext-framed
 *                     (intranet / nested-tunnel only; see v6_raw.go).
 *
 * An empty mode means ModeDefault, matching the official server (the `mode`
 * config key is optional and defaults to `default`).
 */

package snell

import (
	"fmt"
	"strings"
)

// Mode is the canonical encryption-mode selector.
const (
	ModeDefault   = "default"
	ModeUnshaped  = "unshaped"
	ModeUnsafeRaw = "unsafe-raw"
)

// NormalizeMode canonicalizes a user-supplied mode string. Empty maps to
// ModeDefault. It accepts the official spellings plus a couple of obvious
// aliases (`unsafe_raw`, `raw`). Unknown values are rejected.
func NormalizeMode(s string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "default":
		return ModeDefault, nil
	case "unshaped":
		return ModeUnshaped, nil
	case "unsafe-raw", "unsafe_raw", "raw":
		return ModeUnsafeRaw, nil
	default:
		return "", fmt.Errorf("unknown mode %q (use default, unshaped, or unsafe-raw)", s)
	}
}
