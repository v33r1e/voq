package models

import "testing"

func TestValidateProfileName(t *testing.T) {
	forbidden := []string{"", "   ", "default", "DEFAULT", " Default "}
	for _, name := range forbidden {
		if err := ValidateProfileName(name); err == nil {
			t.Errorf("ValidateProfileName(%q) = nil, expected error", name)
		}
	}

	allowed := []string{"alice", "Charlie_99", "default_user", "mydefault"}
	for _, name := range allowed {
		if err := ValidateProfileName(name); err != nil {
			t.Errorf("ValidateProfileName(%q) unexpected error: %v", name, err)
		}
	}
}
