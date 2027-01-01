package gatewayplugin

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const accountInstancesFile = ".gateway-account-instances"

// A verified identity normally uses its original, stable index. Only a
// deletion breaks that correspondence. Persist the next ID before attempting
// to register it so an interrupted registration can retry the same ID. While
// pending, even a credential rediscovered by CPA cannot enter the inventory.
// For a replacement, only files registered for this instance are valid. An
// old Codex duplicate restored after a restart must never win selection.
type accountInstance struct {
	ID    string   `json:"id"`
	Files []string `json:"files"` // hashed names, empty means pending, nil is the unmapped original
}

type accountInstances struct {
	Version  int                        `json:"version"`
	Accounts map[string]accountInstance `json:"accounts"`
}

func loadAccountInstances(dir string) (accountInstances, error) {
	state := accountInstances{Version: 1, Accounts: map[string]accountInstance{}}
	data, exists, err := readControlFile(filepath.Join(dir, accountInstancesFile), 0600)
	if err != nil {
		return state, ErrStateUnavailable
	}
	if !exists {
		return state, nil
	}
	fields, err := decodeObject(data, "version", "accounts")
	if err != nil || string(fields["version"]) != "1" {
		return state, ErrStateUnavailable
	}
	accounts, err := decodeObject(fields["accounts"])
	if err != nil {
		return state, ErrStateUnavailable
	}
	seen := map[string]bool{}
	for key, raw := range accounts {
		provider, base, ok := strings.Cut(key, ":")
		_, err := decodeObject(raw, "id", "files")
		var value accountInstance
		if !ok || accountsPath(provider) == "" || !validAccountID(base) || err != nil ||
			json.Unmarshal(raw, &value) != nil || !validAccountID(value.ID) || value.ID == base || seen[value.ID] || value.Files == nil {
			return state, ErrStateUnavailable
		}
		for _, file := range value.Files {
			if raw, err := hex.DecodeString(file); err != nil || len(raw) != sha256.Size {
				return state, ErrStateUnavailable
			}
		}
		seen[value.ID] = true
		state.Accounts[key] = value
	}
	return state, nil
}

func (state accountInstances) lookup(provider, base string) accountInstance {
	if instance, ok := state.Accounts[provider+":"+base]; ok {
		return instance
	}
	return accountInstance{ID: base}
}

func (inv *Inventory) instance(provider, base string) accountInstance {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	return inv.instances.lookup(provider, base)
}

func (instance accountInstance) activeID(name string) string {
	if instance.Files != nil && !slices.Contains(instance.Files, legacyFileKey(name)) {
		return ""
	}
	return instance.ID
}

func (inv *Inventory) confirmInstance(provider, base string, instance accountInstance, name string) error {
	if instance.activeID(name) != "" {
		return nil
	}
	instance.Files = append(slices.Clone(instance.Files), legacyFileKey(name))
	return inv.saveInstance(provider, base, instance)
}

// The plugin serializes registration and deletion. Keep the inventory lock
// local to each durable transition, never across a Gateway or CPA call.
func (inv *Inventory) replaceInstance(provider, base string) (accountInstance, error) {
	var entropy [8]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return accountInstance{}, ErrStateUnavailable
	}
	next := accountInstance{ID: hex.EncodeToString(entropy[:]), Files: []string{}}
	return next, inv.saveInstance(provider, base, next)
}

func (inv *Inventory) saveInstance(provider, base string, value accountInstance) error {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	key := provider + ":" + base
	if !validAccountID(base) || value.ID == base {
		return ErrStateUnavailable
	}
	if len(value.Files) == 0 {
		for _, current := range inv.instances.Accounts {
			if current.ID == value.ID {
				return ErrStateUnavailable
			}
		}
		for _, account := range inv.byAuthID {
			if account.ID == value.ID {
				return ErrStateUnavailable
			}
		}
	}
	next := inv.instances
	next.Accounts = maps.Clone(next.Accounts)
	next.Accounts[key] = value
	data, err := json.Marshal(next)
	if err != nil || len(data) > 4<<20 || writeControlFile(inv.instancesPath, data) != nil {
		return ErrStateUnavailable
	}
	inv.instances = next
	inv.loadedAt = time.Time{}
	return nil
}
