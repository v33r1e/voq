package security

import "strings"

// ScanMapsForFrida returns true if /proc/self/maps contains an unambiguous Frida injection artifact.
// Root tools (su, magisk) are intentionally ignored.
func ScanMapsForFrida(mapsContent string) bool {
	lower := strings.ToLower(mapsContent)
	return strings.Contains(lower, "frida-agent") ||
		strings.Contains(lower, "frida-gadget") ||
		strings.Contains(lower, "gum-js-loop")
}

// ScanCommForFrida returns true if a thread name matches an unambiguous Frida runtime thread.
func ScanCommForFrida(comm string) bool {
	name := strings.ToLower(strings.TrimSpace(comm))
	return name == "gum-js-loop" || name == "pool-frida" || strings.HasPrefix(name, "frida-")
}
