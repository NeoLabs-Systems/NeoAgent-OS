package neoagent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

const ReleasesRepo = "NeoLabs-Systems/NeoAgent"

// ReleaseAsset describes a NeoAgent .deb release asset on GitHub.
type ReleaseAsset struct {
	TagName     string `json:"tag_name"`
	Name        string `json:"name"`
	DownloadURL string `json:"download_url"`
	Size        int64  `json:"size"`
}

// LoginResult is returned when authenticating against a NeoAgent server.
type LoginResult struct {
	Requires2FA   bool   `json:"requires_2fa"`
	SessionCookie string `json:"session_cookie,omitempty"`
	Username      string `json:"username,omitempty"`
	ServerURL     string `json:"server_url,omitempty"`
	Message       string `json:"message,omitempty"`
}

// AuthProvider describes an OAuth sign-in provider configured on a NeoAgent server.
type AuthProvider struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// OAuthStart holds the redirect URL and state for a browser OAuth login flow.
type OAuthStart struct {
	ServerURL string `json:"server_url"`
	State     string `json:"state"`
	AuthURL   string `json:"auth_url"`
}

// OAuthPollResult represents the current state of an OAuth browser sign-in.
type OAuthPollResult struct {
	Status        string `json:"status"` // pending | authenticated | requires_2fa | error
	SessionCookie string `json:"session_cookie,omitempty"`
	Username      string `json:"username,omitempty"`
	ServerURL     string `json:"server_url,omitempty"`
	Message       string `json:"message,omitempty"`
}

// QRChallenge holds an active passwordless NeoAgent QR/App sign-in challenge.
type QRChallenge struct {
	ChallengeID string `json:"challenge_id"`
	PollToken   string `json:"poll_token"`
	QRPayload   string `json:"qr_payload"`
	QRDataURI   string `json:"qr_data_uri"`
	ServerURL   string `json:"server_url"`
	ExpiresAt   string `json:"expires_at,omitempty"`
}

// QRStatusResult represents the current state of a QR sign-in challenge.
type QRStatusResult struct {
	Status        string `json:"status"` // pending | scanned | approved | declined | expired | cancelled
	SessionCookie string `json:"session_cookie,omitempty"`
	Username      string `json:"username,omitempty"`
	ServerURL     string `json:"server_url,omitempty"`
	Message       string `json:"message,omitempty"`
}

// LoginSession preserves cookies across a two-step password + 2FA login flow.
type LoginSession struct {
	client *http.Client
	jar    *cookiejar.Jar
}

// NewLoginSession creates an isolated HTTP client with a cookie jar for 2FA.
func NewLoginSession() *LoginSession {
	jar, _ := cookiejar.New(nil)
	return &LoginSession{
		jar:    jar,
		client: &http.Client{Timeout: 15 * time.Second, Jar: jar},
	}
}

func normalizeServerURL(raw string) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(raw), "/")
	if base == "" {
		return "", fmt.Errorf("server URL is required")
	}
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		base = "https://" + base
	}
	return base, nil
}

// FindLatestDeb queries GitHub Releases for the newest neoagent-linux-<arch>-<ver>.deb.
func FindLatestDeb(ctx context.Context, arch, channel string) (*ReleaseAsset, error) {
	endpoint := fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", ReleasesRepo)
	if channel == "beta" {
		endpoint = fmt.Sprintf("https://api.github.com/repos/%s/releases?per_page=15", ReleasesRepo)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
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

// StartQRChallenge initiates a passwordless QR / App sign-in challenge on the
// user's NeoAgent server (works natively with 2FA without entering a password).
func StartQRChallenge(ctx context.Context, serverURL, deviceLabel string) (*QRChallenge, error) {
	base, err := normalizeServerURL(serverURL)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(deviceLabel) == "" {
		deviceLabel = "NeoLabs OS"
	}

	body, _ := json.Marshal(map[string]any{
		"requestMetadata": map[string]any{
			"deviceLabel": deviceLabel,
			"platform":    "neolabs-os-installer",
		},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/auth/qr-login/challenge", bytes.NewReader(body))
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

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var parsed map[string]any
	_ = json.Unmarshal(raw, &parsed)
	if resp.StatusCode >= 400 {
		msg, _ := parsed["error"].(string)
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("start QR sign-in failed: %s", msg)
	}

	challengeID, _ := parsed["challengeId"].(string)
	pollToken, _ := parsed["pollToken"].(string)
	qrPayload, _ := parsed["qrPayload"].(string)
	expiresAt, _ := parsed["expiresAt"].(string)
	if challengeID == "" || pollToken == "" || qrPayload == "" {
		return nil, fmt.Errorf("server returned an incomplete QR login challenge")
	}

	pngBytes, err := qrcode.Encode(qrPayload, qrcode.Medium, 220)
	if err != nil {
		return nil, fmt.Errorf("render QR code: %w", err)
	}

	return &QRChallenge{
		ChallengeID: challengeID,
		PollToken:   pollToken,
		QRPayload:   qrPayload,
		QRDataURI:   "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes),
		ServerURL:   base,
		ExpiresAt:   expiresAt,
	}, nil
}

// PollAndClaimQR checks the QR challenge status and, once approved, claims the
// session cookie and username cleanly.
func PollAndClaimQR(ctx context.Context, serverURL, challengeID, pollToken string) (*QRStatusResult, error) {
	base, err := normalizeServerURL(serverURL)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 15 * time.Second}

	payload, _ := json.Marshal(map[string]string{"token": pollToken})
	statusURL := fmt.Sprintf("%s/api/auth/qr-login/challenge/%s/status", base, url.PathEscape(challengeID))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, statusURL, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "neolabs-os-installer")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var st map[string]any
	_ = json.Unmarshal(raw, &st)
	if resp.StatusCode >= 400 {
		msg, _ := st["error"].(string)
		return nil, fmt.Errorf("check sign-in status: %s", msg)
	}

	status, _ := st["status"].(string)
	if status != "approved" {
		return &QRStatusResult{Status: status, ServerURL: base}, nil
	}

	claimURL := fmt.Sprintf("%s/api/auth/qr-login/challenge/%s/claim", base, url.PathEscape(challengeID))
	claimReq, err := http.NewRequestWithContext(ctx, http.MethodPost, claimURL, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	claimReq.Header.Set("Content-Type", "application/json")
	claimReq.Header.Set("User-Agent", "neolabs-os-installer")

	claimResp, err := client.Do(claimReq)
	if err != nil {
		return nil, err
	}
	defer claimResp.Body.Close()

	claimRaw, _ := io.ReadAll(io.LimitReader(claimResp.Body, 1<<20))
	var claimBody map[string]any
	_ = json.Unmarshal(claimRaw, &claimBody)
	if claimResp.StatusCode >= 400 {
		msg, _ := claimBody["error"].(string)
		return nil, fmt.Errorf("claim sign-in session: %s", msg)
	}

	cookie := extractCookies(claimResp.Cookies())
	if cookie == "" {
		return nil, fmt.Errorf("QR sign-in approved, but server did not return a session cookie")
	}

	username := ""
	if u, ok := claimBody["user"].(map[string]any); ok {
		username, _ = u["username"].(string)
	}
	if username == "" {
		username, _ = claimBody["username"].(string)
	}

	return &QRStatusResult{
		Status:        "approved",
		SessionCookie: cookie,
		Username:      username,
		ServerURL:     base,
		Message:       "Approved via NeoAgent — session ready for ISO seeding.",
	}, nil
}

// Login authenticates with username/password (and optional 2FA code) using a
// persistent cookie jar so the 2FA step carries the pending login cookie.
func (s *LoginSession) Login(ctx context.Context, serverURL, username, password, totpCode string) (*LoginResult, error) {
	base, err := normalizeServerURL(serverURL)
	if err != nil {
		return nil, err
	}

	endpoint := base + "/api/auth/login"
	payload := map[string]string{
		"username": username,
		"password": password,
	}
	if strings.TrimSpace(totpCode) != "" {
		endpoint = base + "/api/auth/login/2fa"
		payload = map[string]string{
			"code": strings.TrimSpace(totpCode),
		}
	}

	raw, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "neolabs-os-installer")

	resp, err := s.client.Do(req)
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
		if strings.EqualFold(msg, "Invalid credentials") {
			msg = "Invalid credentials (if this account signs in via OAuth/SSO or Passkey, use OAuth or QR/App sign-in above)"
		}
		return nil, fmt.Errorf("NeoAgent login failed: %s", msg)
	}

	if req2fa, _ := parsed["requiresTwoFactor"].(bool); req2fa {
		return &LoginResult{
			Requires2FA: true,
			ServerURL:   base,
			Username:    username,
			Message:     "Enter your 6-digit 2FA code to finish signing in.",
		}, nil
	}

	cookie := extractCookies(resp.Cookies())
	if cookie == "" {
		if u, err := url.Parse(base); err == nil {
			cookie = extractCookies(s.jar.Cookies(u))
		}
	}
	if cookie == "" {
		return nil, fmt.Errorf("login succeeded but server did not return a session cookie")
	}

	if u, ok := parsed["user"].(map[string]any); ok {
		if un, _ := u["username"].(string); un != "" {
			username = un
		}
	}

	return &LoginResult{
		Requires2FA:   false,
		SessionCookie: cookie,
		Username:      username,
		ServerURL:     base,
		Message:       "Signed in cleanly — session cookie ready for ISO seeding.",
	}, nil
}

func extractCookies(list []*http.Cookie) string {
	var parts []string
	for _, c := range list {
		if c.Value != "" {
			parts = append(parts, fmt.Sprintf("%s=%s", c.Name, c.Value))
		}
	}
	return strings.Join(parts, "; ")
}

// ListAuthProviders queries GET /api/auth/providers on the user's NeoAgent server.
func ListAuthProviders(ctx context.Context, serverURL string) (string, []AuthProvider, error) {
	base, err := normalizeServerURL(serverURL)
	if err != nil {
		return "", nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/auth/providers", nil)
	if err != nil {
		return base, nil, err
	}
	req.Header.Set("User-Agent", "neolabs-os-installer")
	client := &http.Client{Timeout: 12 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return base, nil, fmt.Errorf("connect to NeoAgent server: %w", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var parsed struct {
		Providers []struct {
			ID    string `json:"id"`
			Label string `json:"label"`
			Name  string `json:"name"`
		} `json:"providers"`
	}
	_ = json.Unmarshal(raw, &parsed)
	var out []AuthProvider
	for _, p := range parsed.Providers {
		lbl := p.Label
		if lbl == "" {
			lbl = p.Name
		}
		if lbl == "" {
			lbl = p.ID
		}
		if p.ID != "" {
			out = append(out, AuthProvider{ID: p.ID, Label: lbl})
		}
	}
	return base, out, nil
}

// BeginOAuthLogin initiates an OAuth sign-in flow bound to this LoginSession's
// cookie jar so the user completes OAuth in their system browser.
func (s *LoginSession) BeginOAuthLogin(ctx context.Context, serverURL, providerID string) (*OAuthStart, error) {
	base, err := normalizeServerURL(serverURL)
	if err != nil {
		return nil, err
	}
	body, _ := json.Marshal(map[string]string{"mode": "login"})
	endpoint := fmt.Sprintf("%s/api/auth/providers/%s/begin", base, url.PathEscape(providerID))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "neolabs-os-installer")

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("start OAuth sign-in: %w", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var parsed map[string]any
	_ = json.Unmarshal(raw, &parsed)
	if resp.StatusCode >= 400 {
		msg, _ := parsed["error"].(string)
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("OAuth begin failed: %s", msg)
	}

	authURL, _ := parsed["url"].(string)
	state, _ := parsed["state"].(string)
	if authURL == "" || state == "" {
		return nil, fmt.Errorf("server did not return OAuth redirect URL and state")
	}
	return &OAuthStart{ServerURL: base, State: state, AuthURL: authURL}, nil
}

// PollOAuthComplete polls GET /api/auth/providers/complete?state=<state> using
// the same LoginSession cookie jar that initiated the flow.
func (s *LoginSession) PollOAuthComplete(ctx context.Context, serverURL, state string) (*OAuthPollResult, error) {
	base, err := normalizeServerURL(serverURL)
	if err != nil {
		return nil, err
	}
	endpoint := fmt.Sprintf("%s/api/auth/providers/complete?state=%s", base, url.QueryEscape(state))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "neolabs-os-installer")

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var parsed map[string]any
	_ = json.Unmarshal(raw, &parsed)

	if resp.StatusCode >= 400 {
		msg, _ := parsed["error"].(string)
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return &OAuthPollResult{Status: "error", Message: msg, ServerURL: base}, nil
	}

	if req2fa, _ := parsed["requiresTwoFactor"].(bool); req2fa {
		un := ""
		if u, ok := parsed["user"].(map[string]any); ok {
			un, _ = u["username"].(string)
		}
		return &OAuthPollResult{
			Status:    "requires_2fa",
			Username:  un,
			ServerURL: base,
			Message:   "OAuth verified! Enter your 6-digit 2FA code to complete sign-in.",
		}, nil
	}

	if ok, _ := parsed["success"].(bool); ok {
		cookie := extractCookies(resp.Cookies())
		if cookie == "" {
			if u, err := url.Parse(base); err == nil {
				cookie = extractCookies(s.jar.Cookies(u))
			}
		}
		un := ""
		if u, ok := parsed["user"].(map[string]any); ok {
			un, _ = u["username"].(string)
		}
		return &OAuthPollResult{
			Status:        "authenticated",
			SessionCookie: cookie,
			Username:      un,
			ServerURL:     base,
			Message:       "Signed in via OAuth — session ready for ISO seeding.",
		}, nil
	}

	return &OAuthPollResult{Status: "pending", ServerURL: base}, nil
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
