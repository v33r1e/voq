package storage

import (
	"os"
	"path/filepath"
	"testing"

	"nostr_bbs/pkg/models"
)

func TestDualSlotDEKIsolationRecoveryAndSafeRekey(t *testing.T) {
	tmp := t.TempDir()
	SetBaseDataDir(tmp)
	DisableDBKeyDiskPersistence = true
	t.Cleanup(func() {
		DisableDBKeyDiskPersistence = false
		ClearAllProfileDEKs()
		SetBaseDataDir("")
	})

	// 1. Create Alice (unlocked via global/session key) and Bob (passphrase-locked)
	psAlice, err := NewProfileStorage("alice")
	if err != nil {
		t.Fatalf("NewProfileStorage alice: %v", err)
	}
	psAlice.Close()

	psBob, err := NewProfileStorage("bob")
	if err != nil {
		t.Fatalf("NewProfileStorage bob: %v", err)
	}
	bobDBPath := psBob.DBPath
	psBob.Close()

	// Ensure no db.key was written when DisableDBKeyDiskPersistence is true
	if _, err := os.Stat(filepath.Join(tmp, "db.key")); !os.IsNotExist(err) {
		t.Fatalf("expected no plaintext db.key when DisableDBKeyDiskPersistence=true")
	}

	// 2. Enable passphrase lock on Bob -> triggers Safe Rekey onto fresh DEK
	if err := SetProfilePassphraseLock(bobDBPath, "bob", "secret-pass-123", models.AutoLock5Min); err != nil {
		t.Fatalf("SetProfilePassphraseLock: %v", err)
	}
	if err := SetProfileRecoverySlot(bobDBPath, "bob", "recovery-horse-battery"); err != nil {
		t.Fatalf("SetProfileRecoverySlot: %v", err)
	}

	// 3. Clear Bob's in-memory DEK (simulating lock / app restart)
	ClearProfileDEK(bobDBPath)
	if !IsProfileLocked(bobDBPath) {
		t.Fatalf("expected bob to be locked")
	}

	// Opening Bob without unlocking must fail even though Alice's global key is still in memory
	if _, err := NewProfileStorage("bob"); err == nil {
		t.Fatalf("expected locked bob DB to fail opening without passphrase")
	}

	// Wrong passphrase must fail
	if _, err := UnwrapProfileWithPassphrase(bobDBPath, "wrong-pass"); err == nil {
		t.Fatalf("expected wrong passphrase to fail")
	}

	// 4. Unlock Bob via Recovery Password slot
	if _, err := UnwrapProfileWithRecovery(bobDBPath, "recovery-horse-battery"); err != nil {
		t.Fatalf("UnwrapProfileWithRecovery failed: %v", err)
	}
	psBobRecovered, err := NewProfileStorage("bob")
	if err != nil {
		t.Fatalf("NewProfileStorage bob after recovery unlock failed: %v", err)
	}
	psBobRecovered.Close()

	// 5. Simulate interrupted rekey crash: corrupt main db and leave .rekey.bak with valid backup
	dek, ok := GetProfileDEK(bobDBPath)
	if !ok {
		t.Fatalf("expected bob DEK in memory")
	}
	bakPath := bobDBPath + ".rekey.bak"
	if err := copyFileExact(bobDBPath, bakPath); err != nil {
		t.Fatalf("copyFileExact: %v", err)
	}
	if err := os.WriteFile(bobDBPath, []byte("corrupted-mid-rekey"), 0600); err != nil {
		t.Fatalf("corrupt bobDBPath: %v", err)
	}
	if err := RecoverFromRekeyBackupIfNeeded(bobDBPath, dek); err != nil {
		t.Fatalf("RecoverFromRekeyBackupIfNeeded: %v", err)
	}
	if _, err := os.Stat(bakPath); !os.IsNotExist(err) {
		t.Fatalf("expected .rekey.bak to be removed after recovery")
	}
	psBobRestored, err := NewProfileStorage("bob")
	if err != nil {
		t.Fatalf("NewProfileStorage bob after crash recovery failed: %v", err)
	}
	psBobRestored.Close()
}
