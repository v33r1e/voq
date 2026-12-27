package client

import (
	"encoding/json"
	"strings"

	"nostr_bbs/pkg/clock"
	"nostr_bbs/pkg/crypto/ratchet"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/models"
)

// EnsureAndPublishSignedPrekey loads retained local 7-day Signed Prekeys from SQLite,
// generates a new bundle if missing or rotated (>= 7 days), registers all retained
// local SPKs in RatchetMgr, and publishes the active public bundle as Kind 30078.
func (c *NostrClient) EnsureAndPublishSignedPrekey() error {
	if c == nil || !c.HasPrivKey() || c.RatchetMgr == nil {
		return nil
	}
	now := clock.Unix()
	var activeRec *ratchet.SignedPrekeyRecord

	if c.Storage != nil && c.Storage.DB != nil {
		if rawList, err := c.Storage.DB.LoadSignedPrekeys(c.Storage.ProfileName); err == nil {
			for i, raw := range rawList {
				var rec ratchet.SignedPrekeyRecord
				if json.Unmarshal([]byte(raw), &rec) == nil && rec.SPKID != "" {
					c.RatchetMgr.RegisterLocalSPK(&rec)
					if i == 0 {
						activeRec = &rec
					}
				}
			}
		}
	}

	if activeRec == nil || activeRec.NeedsRotation(now) {
		var newRec *ratchet.SignedPrekeyRecord
		err := c.WithPrivKey(func(priv []byte) error {
			var gErr error
			newRec, gErr = ratchet.GenerateSignedPrekey(priv, now)
			return gErr
		})
		if err != nil {
			return err
		}
		activeRec = newRec
		c.RatchetMgr.RegisterLocalSPK(activeRec)
		if c.Storage != nil && c.Storage.DB != nil {
			if raw, err := activeRec.MarshalJSONString(); err == nil {
				_ = c.Storage.DB.SaveSignedPrekey(c.Storage.ProfileName, activeRec.SPKID, raw, activeRec.CreatedAt, activeRec.ExpiresAt)
				_ = c.Storage.DB.PruneSignedPrekeys(c.Storage.ProfileName, ratchet.SPKMaxRetained)
			}
		}
		logger.Log("SPK", "Generated new 7-day Signed Prekey bundle SPKID=%s", activeRec.SPKID)
	}

	pubBundle := activeRec.PublicBundle()
	if pubBundle == nil {
		return nil
	}
	contentBytes, err := json.Marshal(pubBundle)
	if err != nil {
		return err
	}
	tags := [][]string{
		{"d", models.SPK_D_TAG},
	}
	ev := c.CreateEvent(models.KIND_SIGNED_PREKEY, string(contentBytes), tags)
	c.BroadcastEvent(ev)
	return nil
}

// HandleSignedPrekeyEvent verifies an incoming Kind 30078 Signed Prekey bundle and caches it in RatchetMgr.
func (c *NostrClient) HandleSignedPrekeyEvent(ev *models.Event) bool {
	if c == nil || ev == nil || ev.Kind != models.KIND_SIGNED_PREKEY || c.RatchetMgr == nil {
		return false
	}
	var bundle ratchet.SignedPrekeyPublicBundle
	if err := json.Unmarshal([]byte(strings.TrimSpace(ev.Content)), &bundle); err != nil {
		return false
	}
	if !ratchet.VerifySignedPrekeyBundle(&bundle, ev.PubKey) {
		logger.Log("SPK", "Rejected invalid Signed Prekey signature from %s", ev.PubKey[:min(8, len(ev.PubKey))])
		return false
	}
	if bundle.IsExpired(clock.Unix()) {
		return false
	}
	existing := c.RatchetMgr.GetPeerSPK(ev.PubKey)
	if existing != nil && existing.CreatedAt > bundle.CreatedAt {
		return false
	}
	c.RatchetMgr.SetPeerSPK(ev.PubKey, &bundle)
	return true
}
