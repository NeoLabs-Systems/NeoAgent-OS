package neoagent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteSeedFiles(t *testing.T) {
	dir := t.TempDir()
	err := WriteSeedFiles(dir, "https://agent.neolabs.local", "neo", "session=abc123", "beta", "neolabs-box", true)
	if err != nil {
		t.Fatalf("WriteSeedFiles failed: %v", err)
	}

	prefsRaw, err := os.ReadFile(filepath.Join(dir, "shared_preferences.json"))
	if err != nil {
		t.Fatalf("read shared_preferences.json: %v", err)
	}
	var prefs map[string]any
	if err := json.Unmarshal(prefsRaw, &prefs); err != nil {
		t.Fatalf("parse shared_preferences.json: %v", err)
	}
	if prefs["flutter.backend_url"] != "https://agent.neolabs.local" {
		t.Fatalf("unexpected backend_url: %v", prefs["flutter.backend_url"])
	}
	if prefs["flutter.desktop.companion.enabled"] != true {
		t.Fatalf("expected desktop companion enabled")
	}
	perms, ok := prefs["flutter.computer.local.permissions"].([]any)
	if !ok || len(perms) != 4 {
		t.Fatalf("expected 4 pre-granted permissions, got %v", prefs["flutter.computer.local.permissions"])
	}

	iniRaw, err := os.ReadFile(filepath.Join(dir, "flutter_secure_storage.ini"))
	if err != nil {
		t.Fatalf("read flutter_secure_storage.ini: %v", err)
	}
	if !strings.Contains(string(iniRaw), "auth.sessionCookie.secure=session=abc123") {
		t.Fatalf("missing session cookie in ini:\n%s", string(iniRaw))
	}
}
