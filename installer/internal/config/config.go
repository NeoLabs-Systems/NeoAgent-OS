package config

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"regexp"
	"strings"
)

// BuildConfig holds every user choice from the NeoAgent OS installer wizard.
type BuildConfig struct {
	// Target & boot mode
	Arch     string `json:"arch"`      // "amd64" | "arm64"
	BootMode string `json:"boot_mode"` // "unattended" | "grub_menu"

	// Hardware & weight toggles
	GPUProfile          string `json:"gpu_profile"`   // "minimal" | "mesa" | "nvidia"
	InstallAudio        bool   `json:"install_audio"`
	InstallWiFi         bool   `json:"install_wifi_bt"`
	InstallProxmoxTools bool   `json:"install_proxmox_tools"`
	VirtualVNC          bool   `json:"install_virtual_vnc"`

	// System & access
	Hostname         string `json:"hostname"`
	Username         string `json:"username"`
	SSHPassword      string `json:"ssh_password"`
	SSHPublicKeys    string `json:"ssh_public_keys"`
	GitHubUser       string `json:"github_user"`
	GitHubToken      string `json:"github_token"`
	GitHubName       string `json:"github_name"`
	GitHubEmail      string `json:"github_email"`
	Timezone         string `json:"timezone"`
	Keyboard         string `json:"keyboard"`
	WiFiSSID         string `json:"wifi_ssid"`
	WiFiPass         string `json:"wifi_pass"`
	TailscaleAuthKey string `json:"tailscale_authkey"`

	// NeoAgent Desktop App
	NeoAgentChannel    string `json:"neoagent_channel"`     // "stable" | "beta"
	NeoAgentAutoUpdate bool   `json:"neoagent_auto_update"`
	NeoAgentServerURL  string `json:"neoagent_server_url"`
	NeoAgentUsername   string `json:"neoagent_username"`
	NeoAgentSession    string `json:"neoagent_session"`     // Session cookie (never raw password)
	NeoAgentPreGrant   bool   `json:"neoagent_pre_grant"`   // Pre-grant screen/input/files/shell

	// Optional agent toolbelt
	BrowserChoice    string `json:"browser_choice"` // "chromium" | "chrome" | "none"
	InstallBrowsers  bool   `json:"install_browsers"`
	InstallMediaOCR  bool   `json:"install_media_ocr"`
	InstallDevStack  bool `json:"install_dev_stack"`
	InstallDocker    bool `json:"install_docker"`
	InstallCLIAgents bool `json:"install_cli_agents"`

	// Output
	OutputDir string `json:"output_dir"`
}

var (
	validHostRe = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
	validUserRe = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
)

// Default returns sensible defaults for a lightweight agent-first VM or PC.
func Default() BuildConfig {
	pw, _ := GeneratePassword(16)
	return BuildConfig{
		Arch:               "amd64",
		BootMode:           "unattended",
		GPUProfile:          "minimal",
		InstallAudio:        false,
		InstallWiFi:         false,
		InstallProxmoxTools: true,
		VirtualVNC:          false,
		Hostname:           "neoagent-os",
		Username:           "neo",
		SSHPassword:        pw,
		Timezone:           "UTC",
		Keyboard:           "us",
		NeoAgentChannel:    "beta",
		NeoAgentAutoUpdate: true,
		NeoAgentPreGrant:    true,
		BrowserChoice:       "chromium",
		InstallBrowsers:     true,
		InstallMediaOCR:    true,
		InstallDevStack:    true,
		InstallDocker:      false,
		InstallCLIAgents:   false,
	}
}

// Validate checks all fields before starting an ISO build.
func (c *BuildConfig) Validate() error {
	if c.Arch != "amd64" && c.Arch != "arm64" {
		return fmt.Errorf("unsupported architecture %q (expected amd64 or arm64)", c.Arch)
	}
	if c.BootMode != "unattended" && c.BootMode != "grub_menu" {
		return fmt.Errorf("unsupported boot_mode %q", c.BootMode)
	}
	switch c.GPUProfile {
	case "minimal", "mesa", "nvidia":
	default:
		return fmt.Errorf("unsupported gpu_profile %q", c.GPUProfile)
	}
	if !validHostRe.MatchString(c.Hostname) {
		return fmt.Errorf("invalid hostname %q", c.Hostname)
	}
	if !validUserRe.MatchString(c.Username) {
		return fmt.Errorf("invalid username %q (use lowercase letters, digits, _ or -)", c.Username)
	}
	if strings.TrimSpace(c.SSHPassword) == "" {
		pw, err := GeneratePassword(16)
		if err != nil {
			return fmt.Errorf("generate ssh password: %w", err)
		}
		c.SSHPassword = pw
	}
	if c.NeoAgentChannel != "stable" && c.NeoAgentChannel != "beta" {
		return fmt.Errorf("unsupported neoagent_channel %q", c.NeoAgentChannel)
	}
	if strings.TrimSpace(c.Timezone) == "" {
		c.Timezone = "UTC"
	}
	if strings.TrimSpace(c.Keyboard) == "" {
		c.Keyboard = "us"
	}
	if strings.TrimSpace(c.BrowserChoice) == "" {
		if c.InstallBrowsers {
			c.BrowserChoice = "chromium"
		} else {
			c.BrowserChoice = "none"
		}
	}
	switch c.BrowserChoice {
	case "chromium", "chrome", "none":
	default:
		return fmt.Errorf("unsupported browser_choice %q", c.BrowserChoice)
	}
	c.InstallBrowsers = c.BrowserChoice != "none"
	return nil
}

// GeneratePassword creates a readable, cryptographically random password.
func GeneratePassword(length int) (string, error) {
	const alphabet = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	out := make([]byte, length)
	max := big.NewInt(int64(len(alphabet)))
	for i := range out {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		out[i] = alphabet[n.Int64()]
	}
	return string(out), nil
}

// ProfileEnv renders /etc/neoagent-os/profile.env for first-boot provisioning.
func (c *BuildConfig) ProfileEnv() string {
	b := func(v bool) string {
		if v {
			return "1"
		}
		return "0"
	}
	q := func(s string) string {
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	lines := []string{
		"# Generated by NeoAgent OS Installer",
		"USERNAME=" + q(c.Username),
		"GPU_PROFILE=" + q(c.GPUProfile),
		"INSTALL_AUDIO=" + b(c.InstallAudio),
		"INSTALL_WIFI_BT=" + b(c.InstallWiFi),
		"INSTALL_PROXMOX_TOOLS=" + b(c.InstallProxmoxTools),
		"INSTALL_DOCKER=" + b(c.InstallDocker),
		"BROWSER_CHOICE=" + q(c.BrowserChoice),
		"INSTALL_BROWSERS=" + b(c.InstallBrowsers),
		"INSTALL_MEDIA_OCR=" + b(c.InstallMediaOCR),
		"INSTALL_DEV_STACK=" + b(c.InstallDevStack),
		"INSTALL_CLI_AGENTS=" + b(c.InstallCLIAgents),
		"INSTALL_VIRTUAL_VNC=" + b(c.VirtualVNC),
		"NEOAGENT_CHANNEL=" + q(c.NeoAgentChannel),
		"NEOAGENT_AUTO_UPDATE=" + b(c.NeoAgentAutoUpdate),
		"WIFI_SSID=" + q(c.WiFiSSID),
		"WIFI_PASS=" + q(c.WiFiPass),
		"TAILSCALE_AUTHKEY=" + q(c.TailscaleAuthKey),
	}
	return strings.Join(lines, "\n") + "\n"
}
