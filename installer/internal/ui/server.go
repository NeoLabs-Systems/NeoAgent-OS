package ui

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/NeoLabs-Systems/NeoAgent-OS/installer/internal/config"
	"github.com/NeoLabs-Systems/NeoAgent-OS/installer/internal/flash"
	"github.com/NeoLabs-Systems/NeoAgent-OS/installer/internal/githubauth"
	"github.com/NeoLabs-Systems/NeoAgent-OS/installer/internal/iso"
	"github.com/NeoLabs-Systems/NeoAgent-OS/installer/internal/neoagent"
	"github.com/NeoLabs-Systems/NeoAgent-OS/installer/internal/proxmox"
)

//go:embed assets/*
var assetsFS embed.FS

// Server hosts the embedded NeoAgent OS desktop installer UI on localhost.
type Server struct {
	version string

	mu           sync.Mutex
	building     bool
	lastResult   *iso.BuildResult
	events       []iso.ProgressEvent
	subs         map[chan iso.ProgressEvent]struct{}
	loginSession  *neoagent.LoginSession
	proxmoxClient *proxmox.Client
	pveEvents     []proxmox.UploadProgress
	pveSubs       map[chan proxmox.UploadProgress]struct{}
	closeWin      func()
}

func NewServer(version string) *Server {
	return &Server{
		version:      version,
		subs:         make(map[chan iso.ProgressEvent]struct{}),
		pveSubs:      make(map[chan proxmox.UploadProgress]struct{}),
		loginSession: neoagent.NewLoginSession(),
	}
}

func (s *Server) Start(ctx context.Context, openWindow bool) error {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	url := fmt.Sprintf("http://%s", ln.Addr().String())

	mux := http.NewServeMux()
	subFS, _ := fs.Sub(assetsFS, "assets")
	mux.Handle("/", http.FileServer(http.FS(subFS)))
	mux.HandleFunc("/api/defaults", s.handleDefaults)
	mux.HandleFunc("/api/neoagent/qr/start", s.handleQRStart)
	mux.HandleFunc("/api/neoagent/qr/poll", s.handleQRPoll)
	mux.HandleFunc("/api/neoagent/open-link", s.handleOpenNeoAgentLink)
	mux.HandleFunc("/api/neoagent/providers", s.handleAuthProviders)
	mux.HandleFunc("/api/neoagent/oauth/begin", s.handleOAuthBegin)
	mux.HandleFunc("/api/neoagent/oauth/poll", s.handleOAuthPoll)
	mux.HandleFunc("/api/neoagent/2fa", s.handleNeoAgent2FA)
	mux.HandleFunc("/api/github/start", s.handleGitHubStart)
	mux.HandleFunc("/api/github/poll", s.handleGitHubPoll)
	mux.HandleFunc("/api/usb/drives", s.handleUSBDrives)
	mux.HandleFunc("/api/build", s.handleBuild)
	mux.HandleFunc("/api/build/events", s.handleBuildEvents)
	mux.HandleFunc("/api/flash", s.handleFlash)
	mux.HandleFunc("/api/proxmox/connect", s.handleProxmoxConnect)
	mux.HandleFunc("/api/proxmox/upload", s.handleProxmoxUpload)
	mux.HandleFunc("/api/proxmox/events", s.handleProxmoxEvents)
	mux.HandleFunc("/api/finish", s.handleFinish)

	srv := &http.Server{Handler: mux}
	defer func() {
		iso.CleanupTemporaryFiles(false)
		_ = srv.Close()
	}()

	errCh := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
		close(errCh)
	}()

	fmt.Printf("NeoAgent OS Installer (%s) running at %s\n", s.version, url)

	if !openWindow {
		select {
		case <-ctx.Done():
			return nil
		case err := <-errCh:
			return err
		}
	}

	// Blocks on the main OS thread until the native desktop window closes or
	// /api/finish triggers auto-close.
	return runNativeWindow(ctx, url, func(closeFn func()) {
		s.mu.Lock()
		s.closeWin = closeFn
		s.mu.Unlock()
	})
}

func (s *Server) handleDefaults(w http.ResponseWriter, r *http.Request) {
	cfg := config.Default()
	writeJSON(w, http.StatusOK, map[string]any{
		"version": s.version,
		"host_os": runtime.GOOS,
		"config":  cfg,
	})
}

func (s *Server) handleQRStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ServerURL   string `json:"server_url"`
		DeviceLabel string `json:"device_label"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	ch, err := neoagent.StartQRChallenge(r.Context(), req.ServerURL, req.DeviceLabel)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, ch)
}

func (s *Server) handleQRPoll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ServerURL   string `json:"server_url"`
		ChallengeID string `json:"challenge_id"`
		PollToken   string `json:"poll_token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	res, err := neoagent.PollAndClaimQR(r.Context(), req.ServerURL, req.ChallengeID, req.PollToken)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleOpenNeoAgentLink(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !strings.HasPrefix(req.URL, "neoagent://") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid neoagent:// link"})
		return
	}
	openExternal(req.URL)
	writeJSON(w, http.StatusOK, map[string]bool{"opened": true})
}

func (s *Server) handleAuthProviders(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ServerURL string `json:"server_url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	base, providers, err := neoagent.ListAuthProviders(r.Context(), req.ServerURL)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	if providers == nil {
		providers = []neoagent.AuthProvider{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"server_url": base, "providers": providers})
}

func (s *Server) handleOAuthBegin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ServerURL  string `json:"server_url"`
		ProviderID string `json:"provider_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	s.mu.Lock()
	s.loginSession = neoagent.NewLoginSession()
	sess := s.loginSession
	s.mu.Unlock()

	started, err := sess.BeginOAuthLogin(r.Context(), req.ServerURL, req.ProviderID)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	openExternal(started.AuthURL)
	writeJSON(w, http.StatusOK, started)
}

func (s *Server) handleOAuthPoll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ServerURL string `json:"server_url"`
		State     string `json:"state"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	s.mu.Lock()
	sess := s.loginSession
	s.mu.Unlock()
	if sess == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no active OAuth session"})
		return
	}
	res, err := sess.PollOAuthComplete(r.Context(), req.ServerURL, req.State)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleNeoAgent2FA(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ServerURL string `json:"server_url"`
		Username  string `json:"username"`
		TOTPCode  string `json:"totp_code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}

	s.mu.Lock()
	sess := s.loginSession
	s.mu.Unlock()
	if sess == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no active sign-in session"})
		return
	}

	res, err := sess.Verify2FA(r.Context(), req.ServerURL, req.Username, req.TOTPCode)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGitHubStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	started, err := githubauth.StartDeviceFlow(r.Context())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	openExternal(started.VerificationURI)
	writeJSON(w, http.StatusOK, started)
}

func (s *Server) handleGitHubPoll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		DeviceCode string `json:"device_code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.DeviceCode) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "device_code is required"})
		return
	}
	res, err := githubauth.PollDeviceFlow(r.Context(), req.DeviceCode)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleUSBDrives(w http.ResponseWriter, r *http.Request) {
	drives, err := flash.ListExternalUSBDrives(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if drives == nil {
		drives = []flash.USBDrive{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"drives": drives})
}

func (s *Server) handleBuild(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var cfg config.BuildConfig
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid configuration"})
		return
	}
	if err := cfg.Validate(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	s.mu.Lock()
	if s.building {
		s.mu.Unlock()
		writeJSON(w, http.StatusConflict, map[string]string{"error": "a build is already in progress"})
		return
	}
	s.building = true
	s.events = nil
	s.lastResult = nil
	s.mu.Unlock()

	go func() {
		defer func() {
			s.mu.Lock()
			s.building = false
			s.mu.Unlock()
		}()
		res, err := iso.Build(context.Background(), cfg, s.publish)
		if err != nil {
			s.publish(iso.ProgressEvent{Step: "error", Percent: 0, Message: err.Error(), Error: err.Error(), Done: true})
			return
		}
		s.mu.Lock()
		s.lastResult = res
		s.mu.Unlock()
	}()

	writeJSON(w, http.StatusAccepted, map[string]any{"started": true, "ssh_password": cfg.SSHPassword})
}

func (s *Server) handleBuildEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch := make(chan iso.ProgressEvent, 32)
	s.mu.Lock()
	history := append([]iso.ProgressEvent(nil), s.events...)
	s.subs[ch] = struct{}{}
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.subs, ch)
		s.mu.Unlock()
	}()

	send := func(ev iso.ProgressEvent) {
		b, _ := json.Marshal(ev)
		fmt.Fprintf(w, "data: %s\n\n", b)
		flusher.Flush()
	}

	for _, ev := range history {
		send(ev)
	}

	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-ch:
			send(ev)
			if ev.Done {
				return
			}
		}
	}
}

func (s *Server) handleFlash(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ISOPath string `json:"iso_path"`
		Device  string `json:"device"`
		Confirm string `json:"confirm"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
		return
	}
	if req.Confirm != "ERASE" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "confirmation text must be ERASE"})
		return
	}
	if err := flash.FlashISO(r.Context(), req.ISOPath, req.Device); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"flashed": true, "device": req.Device})
}

func (s *Server) handleProxmoxConnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var creds proxmox.Credentials
	if err := json.NewDecoder(r.Body).Decode(&creds); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid credentials payload"})
		return
	}
	client, res, err := proxmox.Connect(r.Context(), creds)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
		return
	}
	s.mu.Lock()
	s.proxmoxClient = client
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleProxmoxUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ISOPath    string            `json:"iso_path"`
		Node       string            `json:"node"`
		ISOStore   string            `json:"iso_store"`
		VMOptions  proxmox.VMOptions `json:"vm_options"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid upload request"})
		return
	}
	s.mu.Lock()
	client := s.proxmoxClient
	s.pveEvents = nil
	s.mu.Unlock()
	if client == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "connect to Proxmox first"})
		return
	}
	if strings.TrimSpace(req.ISOPath) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no ISO path provided"})
		return
	}

	go func() {
		s.publishPVE(proxmox.UploadProgress{Percent: 2, Message: fmt.Sprintf("Uploading %s to %s (%s)...", filepath.Base(req.ISOPath), req.Node, req.ISOStore)})
		err := client.UploadISO(context.Background(), req.Node, req.ISOStore, req.ISOPath, func(sent, total int64) {
			if total > 0 {
				pct := int(float64(sent) / float64(total) * 88)
				s.publishPVE(proxmox.UploadProgress{
					Percent: pct,
					Message: fmt.Sprintf("Uploading ISO: %.0f / %.0f MB", float64(sent)/(1<<20), float64(total)/(1<<20)),
				})
			}
		})
		if err != nil {
			s.publishPVE(proxmox.UploadProgress{Percent: 0, Message: err.Error(), Error: err.Error(), Done: true})
			return
		}
		if req.VMOptions.CreateVM {
			s.publishPVE(proxmox.UploadProgress{Percent: 92, Message: fmt.Sprintf("Creating VM %d (%s) on %s...", req.VMOptions.VMID, req.VMOptions.Name, req.Node)})
			if err := client.CreateAndStartVM(context.Background(), req.Node, req.ISOStore, filepath.Base(req.ISOPath), req.VMOptions); err != nil {
				s.publishPVE(proxmox.UploadProgress{Percent: 92, Message: err.Error(), Error: err.Error(), Done: true})
				return
			}
			s.publishPVE(proxmox.UploadProgress{
				Percent: 100,
				Message: fmt.Sprintf("✓ Uploaded ISO and started VM %d (%s) on %s!", req.VMOptions.VMID, req.VMOptions.Name, req.Node),
				Done:    true,
				VMID:    req.VMOptions.VMID,
			})
			return
		}
		s.publishPVE(proxmox.UploadProgress{
			Percent: 100,
			Message: fmt.Sprintf("✓ Uploaded %s to %s (%s)!", filepath.Base(req.ISOPath), req.Node, req.ISOStore),
			Done:    true,
		})
	}()

	writeJSON(w, http.StatusAccepted, map[string]bool{"started": true})
}

func (s *Server) handleProxmoxEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch := make(chan proxmox.UploadProgress, 32)
	s.mu.Lock()
	history := append([]proxmox.UploadProgress(nil), s.pveEvents...)
	s.pveSubs[ch] = struct{}{}
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.pveSubs, ch)
		s.mu.Unlock()
	}()

	send := func(ev proxmox.UploadProgress) {
		b, _ := json.Marshal(ev)
		fmt.Fprintf(w, "data: %s\n\n", b)
		flusher.Flush()
	}
	for _, ev := range history {
		send(ev)
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-ch:
			send(ev)
			if ev.Done {
				return
			}
		}
	}
}

func (s *Server) publishPVE(ev proxmox.UploadProgress) {
	s.mu.Lock()
	s.pveEvents = append(s.pveEvents, ev)
	for ch := range s.pveSubs {
		select {
		case ch <- ev:
		default:
		}
	}
	s.mu.Unlock()
}

// handleFinish cleans up temporary files (and optionally the cached base ISO),
// reveals the output ISO in the OS file manager, and closes the native window.
func (s *Server) handleFinish(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		RevealPath  string `json:"reveal_path"`
		RemoveCache bool   `json:"remove_cache"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	if strings.TrimSpace(req.RevealPath) != "" {
		revealFile(req.RevealPath)
	}
	iso.CleanupTemporaryFiles(req.RemoveCache)

	writeJSON(w, http.StatusOK, map[string]bool{"closing": true})

	s.mu.Lock()
	closeFn := s.closeWin
	s.mu.Unlock()
	if closeFn != nil {
		go func() {
			time.Sleep(250 * time.Millisecond)
			closeFn()
		}()
	}
}

func (s *Server) publish(ev iso.ProgressEvent) {
	s.mu.Lock()
	s.events = append(s.events, ev)
	for ch := range s.subs {
		select {
		case ch <- ev:
		default:
		}
	}
	s.mu.Unlock()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func openExternal(target string) {
	switch runtime.GOOS {
	case "darwin":
		_ = exec.Command("open", target).Start()
	case "linux":
		_ = exec.Command("xdg-open", target).Start()
	case "windows":
		_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", target).Start()
	}
}

func revealFile(path string) {
	switch runtime.GOOS {
	case "darwin":
		_ = exec.Command("open", "-R", path).Start()
	case "linux":
		_ = exec.Command("xdg-open", filepath.Dir(path)).Start()
	case "windows":
		_ = exec.Command("explorer", "/select,"+path).Start()
	}
}
