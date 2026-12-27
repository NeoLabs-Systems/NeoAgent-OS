package neoagent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const ReleasesRepo = "NeoLabs-Systems/NeoAgent"

// ReleaseAsset describes a NeoAgent .deb release asset on GitHub.
type ReleaseAsset struct {
	TagName     string `json:"tag_name"`
	Name        string `json:"name"`
	DownloadURL string `json:"download_url"`
	Size        int64  `json:"size"`
}

// LoginResult is returned when authenticating directly against a NeoAgent server.
type LoginResult struct {
	Requires2FA   bool   `json:"requires_2fa"`
	SessionCookie string `json:"session_cookie,omitempty"`
	Username      string `json:"username,omitempty"`
	ServerURL     string `json:"server_url,omitempty"`
	Message       string `json:"message,omitempty"`
}

// FindLatestDeb queries GitHub Releases for the newest neoagent-linux-<arch>-<ver>.deb.
func FindLatestDeb(ctx context.Context, arch, channel string) (*ReleaseAsset, error) {
	url := fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", ReleasesRepo)
	if channel == "beta" {
		url = fmt.Sprintf("https://api.github.com/repos/%s/releases?per_page=15", ReleasesRepo)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "neolabs-os-installer")
	req.Header.Set("Accept", "application/vnd.github+json")

	client := &http.Client{Timeout: 25 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch NeoAgent releases: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub API returned HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}

	type ghAsset struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		Size               int64  `json:"size"`
	}
	type ghRelease struct {
		TagName    string    `json:"tag_name"`
		Draft      bool      `json:"draft"`
		Prerelease bool      `json:"prerelease"`
		Assets     []ghAsset `json:"assets"`
	}

	var releases []ghRelease
	if strings.HasPrefix(strings.TrimSpace(string(body)), "[") {
		if err := json.Unmarshal(body, &releases); err != nil {
			return nil, err
		}
	} else {
		var single ghRelease
		if err := json.Unmarshal(body, &single); err != nil {
			return nil, err
		}
		releases = []ghRelease{single}
	}

	pat := regexp.MustCompile(fmt.Sprintf(`^neoagent-linux-%s-.+\.deb$`, regexp.QuoteMeta(arch)))
	for _, rel := range releases {
		if rel.Draft {
			continue
		}
		if channel == "stable" && rel.Prerelease {
			continue
		}
		for _, a := range rel.Assets {
			if pat.MatchString(a.Name) {
				return &ReleaseAsset{
					TagName:     rel.TagName,
					Name:        a.Name,
					DownloadURL: a.BrowserDownloadURL,
					Size:        a.Size,
				}, nil
			}
		}
	}
	return nil, fmt.Errorf("no NeoAgent .deb found for arch=%s channel=%s", arch, channel)
}

// Login authenticates directly against a user's NeoAgent server and returns
// the session cookie so the OS can be pre-seeded without storing the password.
func Login(ctx context.Context, serverURL, username, password, totpCode string) (*LoginResult, error) {
	base := strings.TrimRight(strings.TrimSpace(serverURL), "/")
	if base == "" {
		return nil, fmt.Errorf("server URL is required")
	}
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		base = "https://" + base
	}

	endpoint := base + "/api/auth/login"
	payload := map[string]string{
		"username": username,
		"password": password,
	}
	if strings.TrimSpace(totpCode) != "" {
		endpoint = base + "/api/auth/login/2fa"
		payload["code"] = strings.TrimSpace(totpCode)
	}

	raw, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "neolabs-os-installer")

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("connect to NeoAgent server: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var parsed map[string]any
	_ = json.Unmarshal(respBody, &parsed)

	if resp.StatusCode >= 400 {
		msg, _ := parsed["error"].(string)
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("NeoAgent login failed: %s", msg)
	}

	if req2fa, _ := parsed["requiresTwoFactor"].(bool); req2fa {
		return &LoginResult{
			Requires2FA: true,
			ServerURL:   base,
			Username:    username,
			Message:     "Two-factor authentication code required.",
		}, nil
	}

	// Extract session cookie from Set-Cookie headers
	var cookies []string
	for _, c := range resp.Cookies() {
		if c.Value != "" {
			cookies = append(cookies, fmt.Sprintf("%s=%s", c.Name, c.Value))
		}
	}
	if len(cookies) == 0 {
		return nil, fmt.Errorf("login succeeded but server did not return a session cookie")
	}

	return &LoginResult{
		Requires2FA:   false,
		SessionCookie: strings.Join(cookies, "; "),
		Username:      username,
		ServerURL:     base,
		Message:       "Signed in cleanly — session cookie ready for ISO seeding.",
	}, nil
}

// WriteSeedFiles writes NeoAgent's Linux shared_preferences.json and
// flutter_secure_storage.ini into targetDir for automatic first-boot sign-in.
func WriteSeedFiles(targetDir, serverURL, username, sessionCookie, channel, hostname string, preGrant bool) error {
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		return err
	}

	prefs := map[string]any{
		"flutter.backend_url":                serverURL,
		"flutter.username":                   username,
		"flutter.auth.sessionCookieBackend":  serverURL,
		"flutter.app.update.channel":         channel,
		"flutter.desktop.askOnClose":         false,
		"flutter.desktop.keepRunningOnClose": true,
		"flutter.desktop.companion.enabled":  true,
		"flutter.desktop.companion.label":    hostname,
	}
	if preGrant {
		prefs["flutter.computer.local.permissions"] = []string{"screen", "input", "files", "shell"}
	}

	prefsBytes, err := json.MarshalIndent(prefs, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(targetDir, "shared_preferences.json"), prefsBytes, 0o600); err != nil {
		return err
	}

	ini := fmt.Sprintf("[secure_storage]\nauth.sessionCookie.secure=%s\n", sessionCookie)
	return os.WriteFile(filepath.Join(targetDir, "flutter_secure_storage.ini"), []byte(ini), 0o600)
}
