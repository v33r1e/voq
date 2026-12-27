package updater

import (
	"fmt"

	"nostr_bbs/pkg/crypto"
)

// DeriveSlotKeypair deterministically derives a hybrid keypair for a maintainer slot (1..10).
// STRICTLY FOR TESTS AND FIXTURES. Never compiled into production application binaries.
func DeriveSlotKeypair(slot int) (*crypto.HybridPrivateKey, *crypto.HybridPublicKey, error) {
	if slot < 1 || slot > TotalMaintainerSlots {
		return nil, nil, fmt.Errorf("maintainer slot must be between 1 and %d", TotalMaintainerSlots)
	}
	info := fmt.Sprintf("nostr-golded-maintainer-slot-%d-seed-v1", slot)
	salt := []byte("nostr-golded-sovereign-release-roster-2026")
	return crypto.DeriveHybridKeyPairFromMasterKey(salt, info)
}
