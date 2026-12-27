package core

import (
	"encoding/json"

	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/models"
)

// PublishToDirectory publishes the current user profile (nickname, about, public key)
// to the Network Directory of the currently active secret or public network.
func (e *Engine) PublishToDirectory(nick, about string) (bool, string) {
	if e == nil {
		return false, "engine not initialized"
	}
	c := e.Client()

	if c == nil {
		return false, "client not running"
	}
	return c.PublishToDirectory(nick, about)
}

// RemoveFromDirectory removes the current user profile from the Network Directory of the current network.
func (e *Engine) RemoveFromDirectory() (bool, string) {
	if e == nil {
		return false, "engine not initialized"
	}
	c := e.Client()

	if c == nil {
		return false, "client not running"
	}
	return c.RemoveFromDirectory()
}

// GetDirectoryJSON returns a JSON array of all discovered DirectoryEntry records in the current network.
func (e *Engine) GetDirectoryJSON() string {
	if e == nil {
		return "[]"
	}
	c := e.Client()

	if c == nil {
		return "[]"
	}

	entries := c.GetDirectoryEntries()
	if entries == nil {
		entries = make([]models.DirectoryEntry, 0)
	}

	data, err := json.Marshal(entries)
	if err != nil {
		logger.Log("CORE", "GetDirectoryJSON marshal error: %v", err)
		return "[]"
	}
	return string(data)
}

// IsSelfInDirectory returns true if the current user profile is registered in the current Network Directory.
func (e *Engine) IsSelfInDirectory() bool {
	if e == nil {
		return false
	}
	c := e.Client()

	if c == nil {
		return false
	}
	return c.IsSelfInDirectory()
}

// FetchDirectory triggers an on-demand network query to discover latest published profiles.
func (e *Engine) FetchDirectory() {
	if e == nil {
		return
	}
	c := e.Client()
	if c == nil {
		return
	}
	c.FetchDirectory()
}

