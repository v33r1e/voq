package models_test

import (
	"encoding/json"
	"testing"

	"nostr_bbs/pkg/models"
)

// FuzzEventUnmarshalAndComputeID tests that arbitrary binary or JSON data
// can be safely parsed as a Nostr Event without crashing, panicking or infinite looping.
func FuzzEventUnmarshalAndComputeID(f *testing.F) {
	// Seed corpus with empty, valid and malformed JSON
	seeds := [][]byte{
		{},
		[]byte("{}"),
		[]byte(`{"id":"","pubkey":"abcd","kind":1,"content":"hello","tags":[],"created_at":100}`),
		[]byte(`["EVENT","sub1",{"id":"1","pubkey":"2","kind":1}]`),
		[]byte(`{"tags": [["t", "test"], null, ["a", "b", "c", "d"]]}`),
		[]byte(`{"content":"\u0000\uffff","kind":-9999}`),
	}
	for _, seed := range seeds {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		var ev models.Event
		if err := json.Unmarshal(data, &ev); err == nil {
			// If JSON parsed into Event, ComputeID must never panic
			_ = ev.ComputeID()
			_ = ev.ToJSON()
		}
	})
}
