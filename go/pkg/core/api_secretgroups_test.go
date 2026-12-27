package core

import (
	"testing"

	"nostr_bbs/pkg/secretgroups"
)

func TestSanitizeSecretGroupUI(t *testing.T) {
	knownPK := "1111111111111111111111111111111111111111111111111111111111111111"
	unknownPK := "2222222222222222222222222222222222222222222222222222222222222222"
	myPK := "3333333333333333333333333333333333333333333333333333333333333333"

	known := map[string]bool{knownPK: true}

	grp := &secretgroups.SecretGroup{
		ID:        "grp1",
		Title:     "Test",
		CreatedBy: unknownPK,
		Members: map[string]*secretgroups.GroupMember{
			knownPK:   {PubKey: knownPK, Nick: "Alice", Role: "member"},
			unknownPK: {PubKey: unknownPK, Nick: "Stranger", Role: "member"},
			myPK:      {PubKey: myPK, Nick: "Me", Role: "admin"},
		},
		Messages: []*secretgroups.GroupMessage{
			{ID: "m1", SenderPK: knownPK, SenderNick: "Alice", Text: "hi"},
			{ID: "m2", SenderPK: unknownPK, SenderNick: "Stranger", Text: "secret"},
			{ID: "m3", SenderPK: myPK, SenderNick: "Me", Text: "yo", IsSelf: true},
		},
	}

	sanitized := SanitizeSecretGroupForUI(grp, known, myPK)
	if sanitized.CreatedBy != "" {
		t.Fatalf("expected unknown CreatedBy to be redacted, got %q", sanitized.CreatedBy)
	}
	if m, ok := sanitized.Members[knownPK]; !ok || !m.CanOpenChat || m.PubKey != knownPK {
		t.Fatalf("expected known member to remain intact with CanOpenChat=true, got %+v", m)
	}
	if _, ok := sanitized.Members[unknownPK]; ok {
		t.Fatalf("expected unknown member map key to be redacted")
	}
	var foundAnon bool
	for k, m := range sanitized.Members {
		if m.Nick == "Stranger" {
			foundAnon = true
			if m.PubKey != "" || m.CanOpenChat || k == unknownPK {
				t.Fatalf("expected unknown member to have redacted pubkey/key and CanOpenChat=false, got key=%q member=%+v", k, m)
			}
		}
	}
	if !foundAnon {
		t.Fatalf("expected anonymized stranger member to be present")
	}

	if !sanitized.Messages[0].CanOpenChat || sanitized.Messages[0].SenderPK != knownPK {
		t.Fatalf("expected known sender message to have CanOpenChat=true and SenderPK, got %+v", sanitized.Messages[0])
	}
	if sanitized.Messages[1].CanOpenChat || sanitized.Messages[1].SenderPK != "" {
		t.Fatalf("expected unknown sender message to have SenderPK redacted and CanOpenChat=false, got %+v", sanitized.Messages[1])
	}
	if sanitized.Messages[2].CanOpenChat {
		t.Fatalf("expected self message to have CanOpenChat=false")
	}
}
