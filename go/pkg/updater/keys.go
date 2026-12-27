package updater

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sync"

	"nostr_bbs/pkg/crypto"
)

const (
	// TotalMaintainerSlots is the number of developer slots in the trust roster (10).
	TotalMaintainerSlots = 10
	// RequiredSignerQuorum is the minimum number of valid signatures needed to accept an update (1).
	RequiredSignerQuorum = 1
)

// MaintainerKey represents a developer public key slot.
type MaintainerKey struct {
	ID         string                  `json:"id"`
	Name       string                  `json:"name"`
	Ed25519Hex string                  `json:"ed25519_hex"`
	MLDSAHex   string                  `json:"mldsa_hex"`
	PublicKey  *crypto.HybridPublicKey `json:"-"`
}

var (
	maintainersMu      sync.RWMutex
	defaultMaintainers []*MaintainerKey

	//go:embed trusted_roster.json
	trustedRosterJSON []byte
)

func initDefaultMaintainers() {
	var roster []struct {
		ID         string `json:"id"`
		Name       string `json:"name"`
		Ed25519Hex string `json:"ed25519_hex"`
		MLDSAHex   string `json:"mldsa_hex"`
	}
	if err := json.Unmarshal(trustedRosterJSON, &roster); err != nil {
		panic(fmt.Sprintf("failed to parse embedded trusted roster: %v", err))
	}

	list := make([]*MaintainerKey, 0, len(roster))
	for _, raw := range roster {
		pub, err := crypto.ParseHybridPublicKeyHex(raw.Ed25519Hex, raw.MLDSAHex)
		if err != nil {
			panic(fmt.Sprintf("failed to parse maintainer public key %s: %v", raw.ID, err))
		}
		list = append(list, &MaintainerKey{
			ID:         raw.ID,
			Name:       raw.Name,
			Ed25519Hex: raw.Ed25519Hex,
			MLDSAHex:   raw.MLDSAHex,
			PublicKey:  pub,
		})
	}
	defaultMaintainers = list
}

// GetTrustedMaintainers returns the list of trusted maintainer keys.
func GetTrustedMaintainers() []*MaintainerKey {
	maintainersMu.RLock()
	defer maintainersMu.RUnlock()
	if defaultMaintainers == nil {
		maintainersMu.RUnlock()
		maintainersMu.Lock()
		if defaultMaintainers == nil {
			initDefaultMaintainers()
		}
		maintainersMu.Unlock()
		maintainersMu.RLock()
	}
	out := make([]*MaintainerKey, len(defaultMaintainers))
	copy(out, defaultMaintainers)
	return out
}

// SetTrustedMaintainers overrides the trusted roster (e.g. for custom deployments or tests).
func SetTrustedMaintainers(keys []*MaintainerKey) {
	maintainersMu.Lock()
	defer maintainersMu.Unlock()
	defaultMaintainers = keys
}

// ResetDefaultMaintainers resets the roster back to the standard 10 slots.
func ResetDefaultMaintainers() {
	maintainersMu.Lock()
	defer maintainersMu.Unlock()
	initDefaultMaintainers()
}

// FindMaintainer returns the maintainer slot by ID, or nil if not found.
func FindMaintainer(id string, roster []*MaintainerKey) *MaintainerKey {
	if roster == nil {
		roster = GetTrustedMaintainers()
	}
	for _, m := range roster {
		if m != nil && m.ID == id {
			return m
		}
	}
	return nil
}
