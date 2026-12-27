package security

import "testing"

func TestScanMapsForFrida(t *testing.T) {
	cleanMaps := `
7f8a1000-7f8a2000 r-xp 00000000 08:01 1234 /data/app/org.nostr.golded/lib/arm64/libgojni.so
7f8a3000-7f8a4000 r-xp 00000000 08:01 5678 /sbin/magisk
7f8a5000-7f8a6000 r-xp 00000000 08:01 9999 /system/bin/su
`
	if ScanMapsForFrida(cleanMaps) {
		t.Fatalf("clean or rooted maps without frida must not trigger")
	}

	fridaMaps := cleanMaps + "7f8b0000-7f8c0000 r-xp 00000000 08:01 7777 /data/local/tmp/frida-agent-64.so\n"
	if !ScanMapsForFrida(fridaMaps) {
		t.Fatalf("expected frida-agent in maps to trigger")
	}
}

func TestScanCommForFrida(t *testing.T) {
	if ScanCommForFrida("Binder:1234_2") || ScanCommForFrida("magiskd") {
		t.Fatalf("normal or root thread names must not trigger")
	}
	if !ScanCommForFrida("gum-js-loop\n") || !ScanCommForFrida("pool-frida") {
		t.Fatalf("expected frida thread names to trigger")
	}
}
