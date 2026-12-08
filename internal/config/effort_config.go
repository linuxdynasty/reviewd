package config

import "fmt"

// validateReasoningEffort checks that val is empty (meaning the engine default)
// or one of the reasoning-effort levels supported across reviewer engines.
func validateReasoningEffort(field, val string) error {
	switch val {
	case "", "off", "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra":
		return nil
	default:
		return fmt.Errorf("%s = %q, must be one of off, none, minimal, low, medium, high, xhigh, max, ultra", field, val)
	}
}
