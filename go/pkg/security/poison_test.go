package security

import (
	"testing"

	"nostr_bbs/pkg/models"
)

func TestEvaluateRuntimeIntegrityBypassedInTestChannel(t *testing.T) {
	prev := models.BuildChannel
	models.BuildChannel = "test"
	defer func() { models.BuildChannel = prev }()

	diagMask.Store(0)
	if got := EvaluateRuntimeIntegrity(); got != 0 {
		t.Fatalf("expected 0 diagnostic mask in test channel, got %d", got)
	}
}

func TestEvaluateRuntimeIntegrityCleanInProdHost(t *testing.T) {
	prev := models.BuildChannel
	models.BuildChannel = "prod"
	defer func() { models.BuildChannel = prev }()

	diagMask.Store(0)
	if got := EvaluateRuntimeIntegrity(); got != 0 {
		t.Fatalf("expected 0 diagnostic mask on clean host, got %d", got)
	}
}
