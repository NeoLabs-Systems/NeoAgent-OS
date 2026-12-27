package iso

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/NeoLabs-Systems/NeoAgent-OS/installer/internal/config"
	"github.com/NeoLabs-Systems/NeoAgent-OS/installer/internal/githubauth"
	"github.com/NeoLabs-Systems/NeoAgent-OS/installer/internal/neoagent"
)

const OSReleasesRepo = "NeoLabs-Systems/NeoAgent-OS"

// BaseISO describes an official Ubuntu 26.04.1 Server ISO image.
type BaseISO struct {
	Arch    string
	Name    string
	URL     string
	AltURL  string
	SHA256  string
	SizeEst string
}

// BaseISOs lists verified Ubuntu 26.04.1 Server base images by architecture.
var BaseISOs = map[string]BaseISO{
	"amd64": {
		Arch:    "amd64",
		Name:    "ubuntu-26.04.1-live-server-amd64.iso",
		URL:     "https://releases.ubuntu.com/26.04/ubuntu-26.04.1-live-server-amd64.iso",
		AltURL:  "https://old-releases.ubuntu.com/releases/26.04/ubuntu-26.04.1-live-server-amd64.iso",
		SHA256:  "cc8a95cde20f6ced61a322420de00f10cc3c90ced545daa46cb9c1a117f1d927",
		SizeEst: "~3.0 GB",
	},
	"arm64": {
		Arch:    "arm64",
		Name:    "ubuntu-26.04.1-live-server-arm64.iso",
		URL:     "https://cdimage.ubuntu.com/releases/26.04/release/ubuntu-26.04.1-live-server-arm64.iso",
		AltURL:  "https://old-releases.ubuntu.com/releases/26.04/ubuntu-26.04.1-live-server-arm64.iso",
		SHA256:  "af78753c94b924c85c4964c670692a853f7c80299a4064e317edad95462e3168",
		SizeEst: "~2.8 GB",
	},
}

// ProgressEvent reports live build progress to the UI or CLI.
type ProgressEvent struct {
	Step    string `json:"step"`
	Percent int    `json:"percent"`
	Message string `json:"message"`
	Done    bool   `json:"done,omitempty"`
	Error   string `json:"error,omitempty"`
	ISOPath string `json:"iso_path,omitempty"`
}

// BuildResult summarizes a completed ISO build.
type BuildResult struct {
	ISOPath     string `json:"iso_path"`
	Arch        string `json:"arch"`
	Hostname    string `json:"hostname"`
	Username    string `json:"username"`
	SSHPassword string `json:"ssh_password"`
	NeoAgentDeb string `json:"neoagent_deb"`
}

// Build creates a customized, bootable NeoAgent OS hybrid ISO image.
func Build(ctx context.Context, cfg config.BuildConfig, emit func(ProgressEvent)) (*BuildResult, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if _, err := exec.LookPath("xorriso"); err != nil {
		return nil, fmt.Errorf("xorriso is required to build ISOs (macOS: brew install xorriso | Ubuntu/Debian: sudo apt install xorriso | Windows: install via WSL2/MSYS2)")
	}

	baseInfo, ok := BaseISOs[cfg.Arch]
	if !ok {
		return nil, fmt.Errorf("unsupported architecture: %s", cfg.Arch)
	}

	cacheDir, err := defaultCacheDir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return nil, err
	}

	outDir := cfg.OutputDir
	if strings.TrimSpace(outDir) == "" {
		home, _ := os.UserHomeDir()
		outDir = filepath.Join(home, "NeoAgent-OS-Builds")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, err
	}

	// Step 1: Locate or fetch NeoAgent OS assets (os/ directory)
	emit(ProgressEvent{Step: "assets", Percent: 5, Message: "Preparing NeoAgent OS overlay and branding assets..."})
	osDir, err := resolveOSAssets(ctx, cacheDir, emit)
	if err != nil {
		return nil, err
	}

	// Step 2: Download & verify Ubuntu 26.04.1 Server base ISO (cached & resumable)
	emit(ProgressEvent{Step: "base_iso", Percent: 12, Message: fmt.Sprintf("Checking Ubuntu 26.04.1 base ISO (%s)...", cfg.Arch)})
	baseISOPath := filepath.Join(cacheDir, baseInfo.Name)
	if err := ensureBaseISO(ctx, baseInfo, baseISOPath, emit); err != nil {
		return nil, err
	}

	// Step 3: Fetch latest NeoAgent .deb for target architecture & channel
	emit(ProgressEvent{Step: "neoagent", Percent: 55, Message: fmt.Sprintf("Fetching latest NeoAgent (%s / %s) from GitHub Releases...", cfg.Arch, cfg.NeoAgentChannel)})
	debAsset, err := neoagent.FindLatestDeb(ctx, cfg.Arch, cfg.NeoAgentChannel)
	if err != nil {
		return nil, fmt.Errorf("resolve NeoAgent .deb: %w", err)
	}
	debPath := filepath.Join(cacheDir, debAsset.Name)
	if _, err := os.Stat(debPath); err != nil {
		if err := downloadFile(ctx, debAsset.DownloadURL, debPath, nil); err != nil {
			return nil, fmt.Errorf("download %s: %w", debAsset.Name, err)
		}
	}

	// Step 4: Stage /neolabs overlay, rendered autoinstall.yaml, grub.cfg, and optional NeoAgent seed
	emit(ProgressEvent{Step: "stage", Percent: 70, Message: "Staging autoinstall config, branding, and NeoAgent package..."})
	stageDir, err := os.MkdirTemp("", "neoagent-os-stage-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stageDir)

	neolabsStage := filepath.Join(stageDir, "neolabs")
	if err := os.MkdirAll(neolabsStage, 0o755); err != nil {
		return nil, err
	}

	// Copy overlay, branding, early.sh, late.sh
	if err := copyDir(filepath.Join(osDir, "overlay"), filepath.Join(neolabsStage, "overlay")); err != nil {
		return nil, fmt.Errorf("copy overlay: %w", err)
	}
	if err := copyDir(filepath.Join(osDir, "branding"), filepath.Join(neolabsStage, "branding")); err != nil {
		return nil, fmt.Errorf("copy branding: %w", err)
	}
	for _, script := range []string{"early.sh", "late.sh"} {
		if err := copyFile(filepath.Join(osDir, "autoinstall", script), filepath.Join(neolabsStage, script), 0o755); err != nil {
			return nil, fmt.Errorf("copy %s: %w", script, err)
		}
	}

	// Copy baked NeoAgent .deb
	if err := copyFile(debPath, filepath.Join(neolabsStage, debAsset.Name), 0o644); err != nil {
		return nil, fmt.Errorf("stage NeoAgent .deb: %w", err)
	}

	// Write profile.env
	if err := os.WriteFile(filepath.Join(neolabsStage, "profile.env"), []byte(cfg.ProfileEnv()), 0o600); err != nil {
		return nil, err
	}

	// Render autoinstall.yaml (user-data for NoCloud datasource)
	pwHash, err := config.HashPasswordSHA512(cfg.SSHPassword)
	if err != nil {
		return nil, fmt.Errorf("hash SSH password: %w", err)
	}
	autoinstallTmpl, err := os.ReadFile(filepath.Join(osDir, "autoinstall", "autoinstall.yaml.tmpl"))
	if err != nil {
		return nil, fmt.Errorf("read autoinstall template: %w", err)
	}
	autoinstall := strings.NewReplacer(
		"@KEYBOARD@", cfg.Keyboard,
		"@TIMEZONE@", cfg.Timezone,
		"@HOSTNAME@", cfg.Hostname,
		"@USERNAME@", cfg.Username,
		"@PASSWORD_HASH@", pwHash,
	).Replace(string(autoinstallTmpl))
	if err := os.WriteFile(filepath.Join(neolabsStage, "user-data"), []byte("#cloud-config\nautoinstall:\n"+indentYAML(autoinstall)), 0o600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(neolabsStage, "meta-data"), []byte("instance-id: neoagent-os\n"), 0o644); err != nil {
		return nil, err
	}

	// Render grub.cfg
	grubTimeout := "5"
	if cfg.BootMode == "grub_menu" {
		grubTimeout = "30"
	}
	grubTmpl, err := os.ReadFile(filepath.Join(osDir, "autoinstall", "grub.cfg.tmpl"))
	if err != nil {
		return nil, fmt.Errorf("read grub template: %w", err)
	}
	grubCfg := strings.ReplaceAll(string(grubTmpl), "@GRUB_TIMEOUT@", grubTimeout)
	if err := os.WriteFile(filepath.Join(stageDir, "grub.cfg"), []byte(grubCfg), 0o644); err != nil {
		return nil, err
	}

	// Gather optional SSH authorized keys (manual + GitHub user)
	sshKeys := strings.TrimSpace(cfg.SSHPublicKeys)
	if strings.TrimSpace(cfg.GitHubUser) != "" {
		if ghKeys, err := fetchGitHubKeys(ctx, strings.TrimSpace(cfg.GitHubUser)); err == nil && ghKeys != "" {
			if sshKeys != "" {
				sshKeys += "\n"
			}
			sshKeys += ghKeys
		}
	}
	if sshKeys != "" {
		if err := os.WriteFile(filepath.Join(neolabsStage, "authorized_keys"), []byte(sshKeys+"\n"), 0o600); err != nil {
			return nil, err
		}
	}

	// Write optional pre-authenticated NeoAgent seed files
	if strings.TrimSpace(cfg.NeoAgentSession) != "" && strings.TrimSpace(cfg.NeoAgentServerURL) != "" {
		seedDir := filepath.Join(neolabsStage, "neoagent-seed")
		if err := neoagent.WriteSeedFiles(
			seedDir,
			cfg.NeoAgentServerURL,
			cfg.NeoAgentUsername,
			cfg.NeoAgentSession,
			cfg.NeoAgentChannel,
			cfg.Hostname,
			cfg.NeoAgentPreGrant,
		); err != nil {
			return nil, fmt.Errorf("write NeoAgent seed files: %w", err)
		}
	}

	// Write optional pre-authenticated GitHub CLI & git seed files
	if strings.TrimSpace(cfg.GitHubToken) != "" && strings.TrimSpace(cfg.GitHubUser) != "" {
		ghSeedDir := filepath.Join(neolabsStage, "gh-seed")
		if err := githubauth.WriteGHSeedFiles(
			ghSeedDir,
			cfg.GitHubUser,
			cfg.GitHubToken,
			cfg.GitHubName,
			cfg.GitHubEmail,
		); err != nil {
			return nil, fmt.Errorf("write GitHub seed files: %w", err)
		}
	}

	// Step 5: Repack ISO with xorriso
	outISO := filepath.Join(outDir, fmt.Sprintf("neoagent-os-%s-%s.iso", cfg.Arch, time.Now().Format("20060102-1504")))
	emit(ProgressEvent{Step: "xorriso", Percent: 82, Message: fmt.Sprintf("Building hybrid ISO (%s)...", filepath.Base(outISO))})

	cmd := exec.CommandContext(ctx, "xorriso",
		"-indev", baseISOPath,
		"-outdev", outISO,
		"-boot_image", "any", "replay",
		"-map", neolabsStage, "/neolabs",
		"-map", filepath.Join(stageDir, "grub.cfg"), "/boot/grub/grub.cfg",
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("xorriso failed: %w\n%s", err, string(output))
	}

	// Save credentials summary alongside ISO (0600)
	credsPath := strings.TrimSuffix(outISO, ".iso") + "-credentials.txt"
	creds := fmt.Sprintf("NeoAgent OS Build Credentials\nISO: %s\nArch: %s\nHostname: %s\nUsername: %s\nSSH Password: %s\nNeoAgent: %s (%s)\n",
		outISO, cfg.Arch, cfg.Hostname, cfg.Username, cfg.SSHPassword, debAsset.Name, cfg.NeoAgentChannel)
	_ = os.WriteFile(credsPath, []byte(creds), 0o600)

	emit(ProgressEvent{
		Step:    "done",
		Percent: 100,
		Message: "NeoAgent OS ISO is ready!",
		Done:    true,
		ISOPath: outISO,
	})

	return &BuildResult{
		ISOPath:     outISO,
		Arch:        cfg.Arch,
		Hostname:    cfg.Hostname,
		Username:    cfg.Username,
		SSHPassword: cfg.SSHPassword,
		NeoAgentDeb: debAsset.Name,
	}, nil
}

func defaultCacheDir() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "neoagent-os"), nil
}

// resolveOSAssets prefers a local repo checkout's os/ directory if present,
// otherwise downloads the public neoagent-os-assets.tar.gz from GitHub Releases.
func resolveOSAssets(ctx context.Context, cacheDir string, emit func(ProgressEvent)) (string, error) {
	if envDir := os.Getenv("NEOAGENT_OS_ASSETS_DIR"); envDir != "" {
		if _, err := os.Stat(filepath.Join(envDir, "autoinstall")); err == nil {
			return envDir, nil
		}
	}
	// Check relative to current working directory and executable directory
	candidates := []string{"os", filepath.Join("..", "os")}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(dir, "os"), filepath.Join(dir, "..", "os"))
	}
	for _, c := range candidates {
		if _, err := os.Stat(filepath.Join(c, "autoinstall", "autoinstall.yaml.tmpl")); err == nil {
			abs, _ := filepath.Abs(c)
			return abs, nil
		}
	}

	// Download public release assets tarball from NeoLabs-Systems/NeoAgent-OS
	tarPath := filepath.Join(cacheDir, "neoagent-os-assets.tar.gz")
	extractDir := filepath.Join(cacheDir, "os-assets")
	url := fmt.Sprintf("https://github.com/%s/releases/latest/download/neoagent-os-assets.tar.gz", OSReleasesRepo)
	emit(ProgressEvent{Step: "assets", Percent: 8, Message: "Downloading NeoAgent OS overlay bundle from GitHub Releases..."})
	if err := downloadFile(ctx, url, tarPath, nil); err != nil {
		return "", fmt.Errorf("could not locate local os/ directory or download %s: %w", url, err)
	}
	_ = os.RemoveAll(extractDir)
	if err := extractTarGz(tarPath, extractDir); err != nil {
		return "", fmt.Errorf("extract os assets: %w", err)
	}
	return filepath.Join(extractDir, "os"), nil
}

func ensureBaseISO(ctx context.Context, info BaseISO, dest string, emit func(ProgressEvent)) error {
	if _, err := os.Stat(dest); err == nil {
		emit(ProgressEvent{Step: "base_iso", Percent: 20, Message: "Verifying cached Ubuntu 26.04.1 ISO checksum..."})
		if ok, _ := verifySHA256Prefix(dest, info.SHA256); ok {
			emit(ProgressEvent{Step: "base_iso", Percent: 50, Message: "Cached Ubuntu 26.04.1 ISO verified."})
			return nil
		}
		_ = os.Remove(dest)
	}

	part := dest + ".part"
	urls := []string{info.URL, info.AltURL}
	var lastErr error
	for _, u := range urls {
		emit(ProgressEvent{Step: "base_iso", Percent: 15, Message: fmt.Sprintf("Downloading %s (%s)...", info.Name, info.SizeEst)})
		lastErr = downloadFile(ctx, u, part, func(done, total int64) {
			if total > 0 {
				pct := 15 + int(float64(done)/float64(total)*35)
				emit(ProgressEvent{
					Step:    "base_iso",
					Percent: pct,
					Message: fmt.Sprintf("Downloading %s: %.0f / %.0f MB", info.Name, float64(done)/(1<<20), float64(total)/(1<<20)),
				})
			}
		})
		if lastErr == nil {
			break
		}
	}
	if lastErr != nil {
		return fmt.Errorf("download %s: %w", info.Name, lastErr)
	}

	emit(ProgressEvent{Step: "base_iso", Percent: 52, Message: "Verifying downloaded ISO SHA-256..."})
	ok, err := verifySHA256Prefix(part, info.SHA256)
	if err != nil {
		return err
	}
	if !ok {
		_ = os.Remove(part)
		return fmt.Errorf("checksum mismatch for %s", info.Name)
	}
	return os.Rename(part, dest)
}

func downloadFile(ctx context.Context, url, dest string, onProgress func(done, total int64)) error {
	var offset int64
	if st, err := os.Stat(dest); err == nil {
		offset = st.Size()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "neoagent-os-installer")
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
		return nil
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, url)
	}

	flags := os.O_CREATE | os.O_WRONLY
	if resp.StatusCode == http.StatusPartialContent {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
		offset = 0
	}

	f, err := os.OpenFile(dest, flags, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()

	total := resp.ContentLength
	if total > 0 {
		total += offset
	}
	written := offset
	buf := make([]byte, 256*1024)
	lastTick := time.Now()
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := f.Write(buf[:n]); wErr != nil {
				return wErr
			}
			written += int64(n)
			if onProgress != nil && time.Since(lastTick) >= 400*time.Millisecond {
				onProgress(written, total)
				lastTick = time.Now()
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if onProgress != nil {
		onProgress(written, total)
	}
	return nil
}

func verifySHA256Prefix(path, expected string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false, err
	}
	got := hex.EncodeToString(h.Sum(nil))
	return strings.HasPrefix(got, strings.ToLower(expected)), nil
}

func fetchGitHubKeys(ctx context.Context, user string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("https://github.com/%s.keys", user), nil)
	if err != nil {
		return "", err
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	return strings.TrimSpace(string(b)), err
}

func indentYAML(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if l != "" {
			lines[i] = "  " + l
		}
	}
	return strings.Join(lines, "\n")
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

func copyDir(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, info.Mode())
		}
		return copyFile(path, target, info.Mode())
	})
}

func extractTarGz(archivePath, destDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	cleanDest := filepath.Clean(destDir) + string(os.PathSeparator)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		target := filepath.Join(destDir, filepath.Clean(hdr.Name))
		if !strings.HasPrefix(target, cleanDest) && target != filepath.Clean(destDir) {
			continue
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, os.FileMode(hdr.Mode)); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode))
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(out, tr)
			closeErr := out.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		}
	}
}
