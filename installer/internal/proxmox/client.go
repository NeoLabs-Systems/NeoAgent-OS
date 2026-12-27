package proxmox

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Credentials authenticates against Proxmox VE via either API Token or Username/Password.
type Credentials struct {
	BaseURL     string `json:"base_url"`
	AuthMode    string `json:"auth_mode"` // "password" | "token"
	Username    string `json:"username"`  // e.g. "root@pam"
	Password    string `json:"password"`
	TokenID     string `json:"token_id"`     // e.g. "root@pam!ai"
	TokenSecret string `json:"token_secret"` // UUID secret
}

// NodeInfo summarizes one Proxmox node and its available storages/bridges.
type NodeInfo struct {
	Name        string   `json:"name"`
	Status      string   `json:"status"`
	MaxCPU      int      `json:"max_cpu"`
	MaxMemGB    int      `json:"max_mem_gb"`
	ISOStores   []string `json:"iso_stores"`
	ImageStores []string `json:"image_stores"`
	Bridges     []string `json:"bridges"`
}

// ConnectResult is returned after logging into Proxmox.
type ConnectResult struct {
	BaseURL  string     `json:"base_url"`
	NextVMID int        `json:"next_vmid"`
	Nodes    []NodeInfo `json:"nodes"`
}

// VMOptions configures optional VM creation after ISO upload.
type VMOptions struct {
	CreateVM    bool   `json:"create_vm"`
	VMID        int    `json:"vmid"`
	Name        string `json:"name"`
	ImageStore  string `json:"image_store"`
	Bridge      string `json:"bridge"`
	Cores       int    `json:"cores"`
	MemoryMB    int    `json:"memory_mb"`
	DiskGB      int    `json:"disk_gb"`
	StartVM     bool   `json:"start_vm"`
}

// UploadProgress streams upload/VM status to the UI.
type UploadProgress struct {
	Percent int    `json:"percent"`
	Message string `json:"message"`
	Done    bool   `json:"done,omitempty"`
	Error   string `json:"error,omitempty"`
	VMID    int    `json:"vmid,omitempty"`
}

// Client talks to a Proxmox VE REST API.
type Client struct {
	baseURL string
	http    *http.Client
	token   string // "PVEAPIToken=..."
	ticket  string // PVEAuthCookie
	csrf    string // CSRFPreventionToken
}

func normalizeBaseURL(raw string) (string, error) {
	u := strings.TrimRight(strings.TrimSpace(raw), "/")
	if u == "" {
		return "", fmt.Errorf("Proxmox URL is required")
	}
	lower := strings.ToLower(u)
	switch {
	case strings.HasPrefix(lower, "https://"):
		u = "https://" + u[len("https://"):]
	case strings.HasPrefix(lower, "http://"):
		u = "http://" + u[len("http://"):]
	default:
		u = "https://" + u
	}
	return u, nil
}

// Connect authenticates to Proxmox and discovers nodes, ISO/disk storages, bridges, and next VMID.
func Connect(ctx context.Context, creds Credentials) (*Client, *ConnectResult, error) {
	base, err := normalizeBaseURL(creds.BaseURL)
	if err != nil {
		return nil, nil, err
	}
	hc := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		},
	}
	c := &Client{baseURL: base, http: hc}

	if creds.AuthMode == "token" || (strings.TrimSpace(creds.TokenID) != "" && strings.TrimSpace(creds.TokenSecret) != "") {
		if strings.TrimSpace(creds.TokenID) == "" || strings.TrimSpace(creds.TokenSecret) == "" {
			return nil, nil, fmt.Errorf("API Token ID and Secret are required")
		}
		c.token = fmt.Sprintf("PVEAPIToken=%s=%s", strings.TrimSpace(creds.TokenID), strings.TrimSpace(creds.TokenSecret))
	} else {
		user := strings.TrimSpace(creds.Username)
		if user == "" {
			user = "root@pam"
		}
		if creds.Password == "" {
			return nil, nil, fmt.Errorf("Proxmox password is required")
		}
		form := url.Values{"username": {user}, "password": {creds.Password}}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api2/json/access/ticket", strings.NewReader(form.Encode()))
		if err != nil {
			return nil, nil, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := hc.Do(req)
		if err != nil {
			return nil, nil, fmt.Errorf("connect to Proxmox: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			return nil, nil, fmt.Errorf("Proxmox login failed (HTTP %d) — check username/password", resp.StatusCode)
		}
		var tk struct {
			Data struct {
				Ticket string `json:"ticket"`
				CSRF   string `json:"CSRFPreventionToken"`
			} `json:"data"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&tk); err != nil || tk.Data.Ticket == "" {
			return nil, nil, fmt.Errorf("Proxmox did not return a login ticket")
		}
		c.ticket = tk.Data.Ticket
		c.csrf = tk.Data.CSRF
	}

	// Fetch nodes
	var nodesResp struct {
		Data []struct {
			Node   string `json:"node"`
			Status string `json:"status"`
			MaxCPU int    `json:"maxcpu"`
			MaxMem int64  `json:"maxmem"`
		} `json:"data"`
	}
	if err := c.getJSON(ctx, "/api2/json/nodes", &nodesResp); err != nil {
		return nil, nil, fmt.Errorf("list Proxmox nodes: %w", err)
	}

	var nextIDResp struct {
		Data any `json:"data"`
	}
	nextVMID := 100
	if err := c.getJSON(ctx, "/api2/json/cluster/nextid", &nextIDResp); err == nil {
		switch v := nextIDResp.Data.(type) {
		case float64:
			nextVMID = int(v)
		case string:
			fmt.Sscanf(v, "%d", &nextVMID)
		}
	}

	var nodes []NodeInfo
	for _, n := range nodesResp.Data {
		if n.Status != "online" {
			continue
		}
		ni := NodeInfo{
			Name:     n.Node,
			Status:   n.Status,
			MaxCPU:   n.MaxCPU,
			MaxMemGB: int(n.MaxMem / (1 << 30)),
		}

		var stResp struct {
			Data []struct {
				Storage string `json:"storage"`
				Content string `json:"content"`
				Active  int    `json:"active"`
			} `json:"data"`
		}
		if err := c.getJSON(ctx, fmt.Sprintf("/api2/json/nodes/%s/storage", url.PathEscape(n.Node)), &stResp); err == nil {
			for _, st := range stResp.Data {
				if strings.Contains(st.Content, "iso") {
					ni.ISOStores = append(ni.ISOStores, st.Storage)
				}
				if strings.Contains(st.Content, "images") {
					ni.ImageStores = append(ni.ImageStores, st.Storage)
				}
			}
		}

		var netResp struct {
			Data []struct {
				Iface  string `json:"iface"`
				Type   string `json:"type"`
				Active int    `json:"active"`
			} `json:"data"`
		}
		if err := c.getJSON(ctx, fmt.Sprintf("/api2/json/nodes/%s/network", url.PathEscape(n.Node)), &netResp); err == nil {
			for _, br := range netResp.Data {
				if br.Type == "bridge" {
					ni.Bridges = append(ni.Bridges, br.Iface)
				}
			}
		}
		if len(ni.Bridges) == 0 {
			ni.Bridges = []string{"vmbr0"}
		}
		nodes = append(nodes, ni)
	}

	return c, &ConnectResult{BaseURL: base, NextVMID: nextVMID, Nodes: nodes}, nil
}

// UploadISO uploads isoPath to Proxmox storage. If a reverse proxy (such as
// Cloudflare) rejects the large POST with 413/502/504/524, it automatically
// falls back to Proxmox's download-url API over a temporary one-time LAN HTTP
// server so Proxmox pulls the ISO directly at full LAN speed.
func (c *Client) UploadISO(ctx context.Context, node, storage, isoPath string, onProgress func(sent, total int64)) error {
	statusCode, err := c.uploadDirect(ctx, node, storage, isoPath, onProgress)
	if err == nil {
		return nil
	}
	// Cloudflare / reverse-proxy body limit or gateway timeout: fall back to LAN pull.
	if statusCode == http.StatusRequestEntityTooLarge ||
		statusCode == http.StatusBadGateway ||
		statusCode == http.StatusGatewayTimeout ||
		statusCode == 524 {
		if pullErr := c.uploadViaLANPull(ctx, node, storage, isoPath, onProgress); pullErr == nil {
			return nil
		} else {
			return fmt.Errorf("direct upload blocked by proxy (HTTP %d) and LAN pull failed (%v) — try connecting with your Proxmox LAN IP (e.g. https://192.168.x.x:8006)", statusCode, pullErr)
		}
	}
	return err
}

func (c *Client) uploadDirect(ctx context.Context, node, storage, isoPath string, onProgress func(sent, total int64)) (int, error) {
	f, err := os.Open(isoPath)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return 0, err
	}
	total := stat.Size()
	filename := filepath.Base(isoPath)

	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)

	go func() {
		defer pw.Close()
		if err := mw.WriteField("content", "iso"); err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		part, err := mw.CreateFormFile("filename", filename)
		if err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		buf := make([]byte, 512*1024)
		var sent int64
		lastTick := time.Now()
		for {
			n, rerr := f.Read(buf)
			if n > 0 {
				if _, werr := part.Write(buf[:n]); werr != nil {
					_ = pw.CloseWithError(werr)
					return
				}
				sent += int64(n)
				if onProgress != nil && time.Since(lastTick) >= 350*time.Millisecond {
					onProgress(sent, total)
					lastTick = time.Now()
				}
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				_ = pw.CloseWithError(rerr)
				return
			}
		}
		if onProgress != nil {
			onProgress(total, total)
		}
		if err := mw.Close(); err != nil {
			_ = pw.CloseWithError(err)
		}
	}()

	endpoint := fmt.Sprintf("%s/api2/json/nodes/%s/storage/%s/upload", c.baseURL, url.PathEscape(node), url.PathEscape(storage))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, pr)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	c.applyAuth(req, true)

	resp, err := c.http.Do(req)
	if err != nil {
		return 0, fmt.Errorf("upload ISO to Proxmox: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return resp.StatusCode, fmt.Errorf("Proxmox upload failed (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return resp.StatusCode, nil
}

// uploadViaLANPull serves the ISO over a temporary one-time-token local LAN HTTP
// endpoint and instructs Proxmox to pull it directly via its download-url API.
func (c *Client) uploadViaLANPull(ctx context.Context, node, storage, isoPath string, onProgress func(sent, total int64)) error {
	lanIP, err := detectLANIP()
	if err != nil {
		return err
	}
	stat, err := os.Stat(isoPath)
	if err != nil {
		return err
	}
	total := stat.Size()
	filename := filepath.Base(isoPath)

	tokBytes := make([]byte, 16)
	_, _ = rand.Read(tokBytes)
	token := hex.EncodeToString(tokBytes)
	route := "/dl/" + token + "/" + filename

	ln, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		return err
	}
	port := ln.Addr().(*net.TCPAddr).Port

	mux := http.NewServeMux()
	mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
		f, err := os.Open(isoPath)
		if err != nil {
			http.Error(w, "file not found", http.StatusNotFound)
			return
		}
		defer f.Close()
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", fmt.Sprintf("%d", total))
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		buf := make([]byte, 512*1024)
		var sent int64
		lastTick := time.Now()
		for {
			n, rerr := f.Read(buf)
			if n > 0 {
				if _, werr := w.Write(buf[:n]); werr != nil {
					return
				}
				sent += int64(n)
				if onProgress != nil && time.Since(lastTick) >= 350*time.Millisecond {
					onProgress(sent, total)
					lastTick = time.Now()
				}
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				return
			}
		}
		if onProgress != nil {
			onProgress(total, total)
		}
	})

	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	pullURL := fmt.Sprintf("http://%s:%d%s", lanIP, port, route)
	form := url.Values{
		"content":  {"iso"},
		"filename": {filename},
		"url":      {pullURL},
	}
	endpoint := fmt.Sprintf("%s/api2/json/nodes/%s/storage/%s/download-url", c.baseURL, url.PathEscape(node), url.PathEscape(storage))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	c.applyAuth(req, true)

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var taskResp struct {
		Data string `json:"data"`
	}
	_ = json.Unmarshal(body, &taskResp)
	if taskResp.Data == "" {
		return nil
	}

	// Poll the Proxmox download-url task until completion.
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(1500 * time.Millisecond):
		}
		var st struct {
			Data struct {
				Status     string `json:"status"`
				ExitStatus string `json:"exitstatus"`
			} `json:"data"`
		}
		taskPath := fmt.Sprintf("/api2/json/nodes/%s/tasks/%s/status", url.PathEscape(node), url.PathEscape(taskResp.Data))
		if err := c.getJSON(ctx, taskPath, &st); err != nil {
			continue
		}
		if st.Data.Status == "stopped" {
			if st.Data.ExitStatus != "OK" {
				return fmt.Errorf("Proxmox download task failed: %s", st.Data.ExitStatus)
			}
			return nil
		}
	}
}

func detectLANIP() (string, error) {
	conn, err := net.Dial("udp", "1.1.1.1:80")
	if err != nil {
		return "", fmt.Errorf("detect LAN IP: %w", err)
	}
	defer conn.Close()
	addr := conn.LocalAddr().(*net.UDPAddr)
	return addr.IP.String(), nil
}

// CreateAndStartVM creates a KVM VM booted from the uploaded ISO and optionally starts it.
func (c *Client) CreateAndStartVM(ctx context.Context, node, isoStorage, isoFilename string, opts VMOptions) error {
	if opts.Cores <= 0 {
		opts.Cores = 4
	}
	if opts.MemoryMB <= 0 {
		opts.MemoryMB = 8192
	}
	if opts.DiskGB <= 0 {
		opts.DiskGB = 64
	}
	if strings.TrimSpace(opts.Name) == "" {
		opts.Name = "neoagent-os"
	}
	if strings.TrimSpace(opts.Bridge) == "" {
		opts.Bridge = "vmbr0"
	}

	balloonMin := opts.MemoryMB / 2
	if balloonMin < 1024 {
		balloonMin = opts.MemoryMB
	}

	form := url.Values{
		"vmid":    {fmt.Sprintf("%d", opts.VMID)},
		"name":    {opts.Name},
		"ostype":  {"l26"},
		"cpu":     {"host"},
		"cores":   {fmt.Sprintf("%d", opts.Cores)},
		"memory":  {fmt.Sprintf("%d", opts.MemoryMB)},
		"balloon": {fmt.Sprintf("%d", balloonMin)},
		"scsihw":  {"virtio-scsi-pci"},
		"scsi0":   {fmt.Sprintf("%s:%d,discard=on", opts.ImageStore, opts.DiskGB)},
		"ide2":    {fmt.Sprintf("%s:iso/%s,media=cdrom", isoStorage, isoFilename)},
		"boot":    {"order=scsi0;ide2"},
		"net0":    {fmt.Sprintf("virtio,bridge=%s", opts.Bridge)},
		"vga":     {"std"},
		"agent":   {"enabled=1,fstrim_cloned_disks=1"},
		"onboot":  {"1"},
	}

	endpoint := fmt.Sprintf("%s/api2/json/nodes/%s/qemu", c.baseURL, url.PathEscape(node))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	c.applyAuth(req, true)

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("create VM: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return fmt.Errorf("create VM failed (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	if !opts.StartVM {
		return nil
	}

	// Give Proxmox a moment to finish allocating the VM config/disk before starting.
	time.Sleep(2 * time.Second)
	startURL := fmt.Sprintf("%s/api2/json/nodes/%s/qemu/%d/status/start", c.baseURL, url.PathEscape(node), opts.VMID)
	sreq, err := http.NewRequestWithContext(ctx, http.MethodPost, startURL, nil)
	if err != nil {
		return err
	}
	c.applyAuth(sreq, true)
	sresp, err := c.http.Do(sreq)
	if err != nil {
		return fmt.Errorf("start VM: %w", err)
	}
	defer sresp.Body.Close()
	sbody, _ := io.ReadAll(io.LimitReader(sresp.Body, 1<<20))
	if sresp.StatusCode >= 400 {
		return fmt.Errorf("start VM failed (HTTP %d): %s", sresp.StatusCode, strings.TrimSpace(string(sbody)))
	}
	return nil
}

func (c *Client) getJSON(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return err
	}
	c.applyAuth(req, false)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
}

func (c *Client) applyAuth(req *http.Request, isWrite bool) {
	if c.token != "" {
		req.Header.Set("Authorization", c.token)
		return
	}
	if c.ticket != "" {
		req.AddCookie(&http.Cookie{Name: "PVEAuthCookie", Value: c.ticket})
		if isWrite && c.csrf != "" {
			req.Header.Set("CSRFPreventionToken", c.csrf)
		}
	}
}
