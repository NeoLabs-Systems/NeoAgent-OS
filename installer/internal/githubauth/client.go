package githubauth

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Public OAuth App Client ID used by GitHub CLI (`gh`) for Device Flow.
const DeviceClientID = "178c6fc778ccc68e1d6a"

// DeviceStart holds the user-facing code and verification URL for GitHub Device Flow.
type DeviceStart struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	Interval        int    `json:"interval"`
	ExpiresIn       int    `json:"expires_in"`
}

// DevicePollResult reports the status of a pending GitHub Device Flow sign-in.
type DevicePollResult struct {
	Status   string `json:"status"` // pending | authenticated | expired | denied | error
	Token    string `json:"token,omitempty"`
	Username string `json:"username,omitempty"`
	Name     string `json:"name,omitempty"`
	Email    string `json:"email,omitempty"`
	Message  string `json:"message,omitempty"`
}

// StartDeviceFlow initiates GitHub's OAuth Device Flow (zero password, 2FA-native).
func StartDeviceFlow(ctx context.Context) (*DeviceStart, error) {
	form := url.Values{
		"client_id": {DeviceClientID},
		"scope":     {"repo read:org gist workflow"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://github.com/login/device/code", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "neoagent-os-installer")

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("start GitHub sign-in: %w", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("GitHub device flow returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out DeviceStart
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if out.DeviceCode == "" || out.UserCode == "" {
		return nil, fmt.Errorf("GitHub returned an incomplete device code response")
	}
	if out.VerificationURI == "" {
		out.VerificationURI = "https://github.com/login/device"
	}
	if out.Interval < 5 {
		out.Interval = 5
	}
	return &out, nil
}

// PollDeviceFlow checks whether the user approved the device code in their browser.
func PollDeviceFlow(ctx context.Context, deviceCode string) (*DevicePollResult, error) {
	form := url.Values{
		"client_id":   {DeviceClientID},
		"device_code": {deviceCode},
		"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://github.com/login/oauth/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "neoagent-os-installer")

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var parsed struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
		ErrorDesc   string `json:"error_description"`
	}
	_ = json.Unmarshal(raw, &parsed)

	if parsed.AccessToken != "" {
		login, name, email := fetchUserProfile(ctx, parsed.AccessToken)
		return &DevicePollResult{
			Status:   "authenticated",
			Token:    parsed.AccessToken,
			Username: login,
			Name:     name,
			Email:    email,
			Message:  fmt.Sprintf("Signed in to GitHub as %s — gh CLI & git will be pre-authenticated on the VM.", login),
		}, nil
	}

	switch parsed.Error {
	case "authorization_pending", "slow_down":
		return &DevicePollResult{Status: "pending"}, nil
	case "expired_token":
		return &DevicePollResult{Status: "expired", Message: "GitHub sign-in code expired. Try again."}, nil
	case "access_denied":
		return &DevicePollResult{Status: "denied", Message: "GitHub sign-in was cancelled."}, nil
	default:
		msg := parsed.ErrorDesc
		if msg == "" {
			msg = parsed.Error
		}
		return &DevicePollResult{Status: "error", Message: msg}, nil
	}
}

func fetchUserProfile(ctx context.Context, token string) (login, name, email string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/user", nil)
	if err != nil {
		return "", "", ""
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "neoagent-os-installer")
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", "", ""
	}
	defer resp.Body.Close()
	var u struct {
		Login string `json:"login"`
		Name  string `json:"name"`
		Email string `json:"email"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&u)
	return u.Login, u.Name, u.Email
}

// WriteGHSeedFiles stages gh CLI hosts.yml and git identity for first-boot setup.
func WriteGHSeedFiles(targetDir, username, token, name, email string) error {
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		return err
	}
	hosts := fmt.Sprintf("github.com:\n    oauth_token: %s\n    user: %s\n    git_protocol: https\n", token, username)
	if err := os.WriteFile(filepath.Join(targetDir, "hosts.yml"), []byte(hosts), 0o600); err != nil {
		return err
	}
	if name == "" {
		name = username
	}
	q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
	ident := fmt.Sprintf("GIT_NAME=%s\nGIT_EMAIL=%s\n", q(name), q(email))
	return os.WriteFile(filepath.Join(targetDir, "git_identity.env"), []byte(ident), 0o600)
}
