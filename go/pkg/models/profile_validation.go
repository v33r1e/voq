package models

import (
	"fmt"
	"strings"
)

// IsReservedProfileName reports whether name is the forbidden "default" profile.
func IsReservedProfileName(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), "default")
}

// ValidateProfileName ensures a user profile name is non-empty and not the forbidden "default" account.
func ValidateProfileName(name string) error {
	clean := strings.TrimSpace(name)
	if clean == "" {
		return fmt.Errorf("profile name cannot be empty")
	}
	if strings.ContainsAny(clean, "/\\\x00") || strings.Contains(clean, "..") {
		return fmt.Errorf("profile name contains invalid path characters")
	}
	if IsReservedProfileName(clean) {
		return fmt.Errorf("the 'default' account is reserved: create or select a profile with a unique nickname")
	}
	return nil
}
