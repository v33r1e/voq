package mobile

import (
	"encoding/json"
	"testing"
)

func TestMobileVoiceScrambler(t *testing.T) {
	eng := &Engine{}

	// When client is nil
	if eng.GetVoiceScrambler() != "off" {
		t.Fatalf("Expected 'off', got %s", eng.GetVoiceScrambler())
	}
	if eng.CycleVoiceScrambler() != "off" {
		t.Fatalf("Expected 'off' when client nil, got %s", eng.CycleVoiceScrambler())
	}

	statusJSON := eng.GetCallStatusJSON()
	if statusJSON != `{"is_active":false}` {
		t.Fatalf("Expected inactive JSON, got %s", statusJSON)
	}

	// Verify JSON structure unmarshaling
	var statusMap map[string]interface{}
	dummyStatusJSON := `{"is_active":true,"scrambler_mode":"deep"}`
	if err := json.Unmarshal([]byte(dummyStatusJSON), &statusMap); err != nil {
		t.Fatalf("Failed to parse status JSON: %v", err)
	}
	if statusMap["scrambler_mode"] != "deep" {
		t.Fatalf("Expected 'deep', got %v", statusMap["scrambler_mode"])
	}
}
