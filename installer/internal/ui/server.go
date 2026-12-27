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
	"runtime"
	"sync"

	"github.com/NeoLabs-Systems/NeoLabs-OS/installer/internal/config"
	"github.com/NeoLabs-Systems/NeoLabs-OS/installer/internal/flash"
	"github.com/NeoLabs-Systems/NeoLabs-OS/installer/internal/iso"
	"github.com/NeoLabs-Systems/NeoLabs-OS/installer/internal/neoagent"
)

//go:embed assets/*
var assetsFS embed.FS

// Server hosts the embedded NeoLabs OS desktop installer UI on localhost.
type Server struct {
	version string

	mu         sync.Mutex
	building   bool
	lastResult *iso.BuildResult
	events     []iso.ProgressEvent
	subs       map[chan iso.ProgressEvent]struct{}
}

func NewServer(version string) *Server {
	return &Server{
		version: version,
		subs:    make(map[chan iso.ProgressEvent]struct{}),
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
	mux.HandleFunc("/api/neoagent/login", s.handleNeoAgentLogin)
	mux.HandleFunc("/api/usb/drives", s.handleUSBDrives)
	mux.HandleFunc("/api/build", s.handleBuild)
	mux.HandleFunc("/api/build/events", s.handleBuildEvents)
	mux.HandleFunc("/api/flash", s.handleFlash)

	srv := &http.Server{Handler: mux}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()

	fmt.Printf("NeoLabs OS Installer (%s) running at %s\n", s.version, url)
	if openWindow {
		openAppWindow(url)
	}
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func (s *Server) handleDefaults(w http.ResponseWriter, r *http.Request) {
	cfg := config.Default()
	if runtime.GOARCH == "arm64" {
		cfg.Arch = "arm64"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version": s.version,
		"host_os": runtime.GOOS,
		"config":  cfg,
	})
}

func (s *Server) handleNeoAgentLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ServerURL string `json:"server_url"`
		Username  string `json:"username"`
		Password  string `json:"password"`
		TOTPCode  string `json:"totp_code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	res, err := neoagent.Login(r.Context(), req.ServerURL, req.Username, req.Password, req.TOTPCode)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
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

func openAppWindow(url string) {
	switch runtime.GOOS {
	case "darwin":
		_ = exec.Command("open", url).Start()
	case "linux":
		for _, bin := range []string{"google-chrome", "chromium", "chromium-browser"} {
			if p, err := exec.LookPath(bin); err == nil {
				_ = exec.Command(p, "--app="+url).Start()
				return
			}
		}
		_ = exec.Command("xdg-open", url).Start()
	case "windows":
		_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	}
}
