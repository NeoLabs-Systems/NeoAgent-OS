package config

import (
	"strings"
	"testing"
)

func TestDefaultConfigValidates(t *testing.T) {
	cfg := Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default().Validate() failed: %v", err)
	}
	if len(cfg.SSHPassword) < 12 {
		t.Fatalf("expected strong generated SSH password, got len=%d", len(cfg.SSHPassword))
	}
}

func TestProfileEnvEscaping(t *testing.T) {
	cfg := Default()
	cfg.WiFiSSID = "Neo's Lab"
	cfg.GPUProfile = "mesa"
	cfg.InstallDocker = true
	cfg.BrowserChoice = "chrome"
	env := cfg.ProfileEnv()
	if !strings.Contains(env, "GPU_PROFILE='mesa'") {
		t.Fatalf("missing GPU_PROFILE in env:\n%s", env)
	}
	if !strings.Contains(env, "BROWSER_CHOICE='chrome'") {
		t.Fatalf("missing BROWSER_CHOICE='chrome' in env:\n%s", env)
	}
	if !strings.Contains(env, "INSTALL_DOCKER=1") {
		t.Fatalf("missing INSTALL_DOCKER=1 in env:\n%s", env)
	}
	if !strings.Contains(env, "INSTALL_PROXMOX_TOOLS=1") {
		t.Fatalf("expected default INSTALL_PROXMOX_TOOLS=1 in env:\n%s", env)
	}
	if !strings.Contains(env, `WIFI_SSID='Neo'\''s Lab'`) {
		t.Fatalf("single quote not escaped in WIFI_SSID:\n%s", env)
	}
}

func TestHashPasswordSHA512Format(t *testing.T) {
	// Known test vector from Ulrich Drepper's SHA-512 crypt spec:
	// key="Hello world!", salt="saltstring", rounds=5000
	got := sha512Crypt([]byte("Hello world!"), []byte("saltstring"), 5000)
	want := "$6$saltstring$svn8UoSVapNtMuq1ukKS4tPQd8iKwSMHWjl/O817G3uBnIFNjnQJuesI68u4OTLiBFdcbYEdFCoEOfaS35inz1"
	if got != want {
		t.Fatalf("sha512Crypt vector mismatch:\ngot:  %s\nwant: %s", got, want)
	}

	h, err := HashPasswordSHA512("secret-pass")
	if err != nil {
		t.Fatalf("HashPasswordSHA512 failed: %v", err)
	}
	if !strings.HasPrefix(h, "$6$") || len(strings.Split(h, "$")) != 4 {
		t.Fatalf("unexpected SHA-512 crypt format: %s", h)
	}
}
