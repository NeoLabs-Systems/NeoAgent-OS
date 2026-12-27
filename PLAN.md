# NeoAgent OS — Architecture & Implementation Plan

> **A lightweight, agent-first Linux desktop operating system branded by NeoLabs, built to run autonomous AI agents with minimal friction and NeoAgent pre-installed.**

---

## 1. Vision & Goals

NeoAgent OS is a dedicated, lightweight desktop operating system designed specifically for running AI agents (in virtual machines or on dedicated hardware) without the constant permission prompts, sleep interruptions, sandbox restrictions, and desktop bloat of consumer operating systems.

### Core Principles
1. **Unrestricted by Design (Machine-as-Sandbox):** The OS itself is the boundary. Agents running inside NeoAgent OS get passwordless `sudo`, relaxed Polkit rules, unprivileged user namespaces (for Chromium, Playwright, and Electron), raised kernel/file limits, and zero sleep/suspend interruptions.
2. **Ultra-Lightweight, Modern NeoLabs Desktop:** Built on bleeding-edge **Ubuntu 26.04 Server (minimal)** with zero `snapd` or desktop bloat, topped with a finely styled **X11 + Openbox + tint2** desktop in the NeoLabs visual identity.
3. **NeoAgent First-Class Citizen:** Ships with the latest **NeoAgent Linux Desktop App** (`.deb`, desktop-only, non-server) baked in from `NeoLabs-Systems/NeoAgent` GitHub Releases, with optional pre-authentication & pre-granted device permissions right from the installer, plus an optional auto-updater.
4. **Portable Cross-Platform Installer App:** A standalone, portable **Go desktop app** (macOS, Linux, Windows — built and released on every change via GitHub Actions) that walks the user through every option, builds a customized bootable hybrid `.iso` (for VMs and bare metal), and optionally flashes & verifies a USB drive.
5. **Multi-Architecture Ready:** Designed for **x86_64 (`amd64`)** and **ARM64 (`arm64`)** from the start (tracked alongside ARM64 Linux `.deb` support in `NeoLabs-Systems/NeoAgent`).
6. **Future Cloud Computer Replacement:** Designed so NeoAgent OS can later replace the installable guest VM image inside NeoAgent itself.

---

## 2. Base OS & Hardware Profiles

### Base Distribution
* **Ubuntu 26.04 Server (bleeding edge)** — minimal server base ISO, repacked via `xorriso` with `autoinstall` + custom root filesystem overlay + optional pre-baked package layer.
* **No `snapd`:** `snapd` is pinned/blocked via `/etc/apt/preferences.d/no-snapd` and removed so packages stay fast, native, and predictable.
* **Stripped Bloat:** No GNOME, no LibreOffice, no mail clients, no games, no CUPS/printing stack, no file indexers, no telemetry.

### Configurable Hardware & Weight Profiles (Selectable in Installer)
Users can keep the image ultra-minimal (especially for VMs) or enable hardware drivers for bare-metal PCs:
* **GPU Drivers:**
  * `Minimal / VM` (default for VMs — VirtIO/software rendering, smallest footprint)
  * `Intel / AMD` (Mesa open-source drivers + VA-API)
  * `NVIDIA` (proprietary drivers + kernel modules)
* **Audio Stack:** Optional PipeWire/PulseAudio toggle (useful for NeoAgent voice / media; off for minimal VMs).
* **Wi-Fi & Bluetooth Firmware:** Toggleable (on for bare-metal laptops/mini-PCs, off for VMs).
* **Virtualization / Containers:** Optional Docker and KVM/QEMU toggles.

---

## 3. Desktop Environment & NeoLabs Branding

### Why X11 + Openbox + tint2
NeoAgent's Linux desktop control uses `xdotool` for mouse/keyboard input and `gnome-screenshot` for screen capture, which requires an **X11 (Xorg)** session. Openbox + tint2 runs under ~200 MB RAM while giving agents and humans a fast, deterministic, clean desktop.

### Visual Identity (NeoLabs Palette)
Matches the NeoLabs design language:
* **Backgrounds:** `#0b100d` (base), `#0e1511` (surface), `#121a15` (cards/bars), `#1a2219` (elevated)
* **Foregrounds:** `#ecefe5` (primary ink), `#aeb7a6` (secondary), `#868f7e` (muted)
* **Accents:** `#e1b052` (NeoLabs gold), `#8fb08a` (ok/status), `#c9705f` (alert/rust)
* **Typography:** `Geist` (UI) and `Geist Mono` / `JetBrains Mono` (terminal & code)

### Desktop Stack (Modernized Openbox)
* **Zero Login Screen:** Boots directly into the X11 + Openbox session via `tty1` systemd autologin + `startx` (no display manager greeter overhead).
* **Boot Branding:** Custom dark NeoLabs **GRUB** theme + **Plymouth** splash screen + `/etc/os-release` & `/etc/update-motd.d/` branding.
* **Window Manager:** Custom NeoLabs **Openbox** theme (crisp 1px `#263229` borders, minimal dark titlebars, `#e1b052` gold active accent, clean vector window controls, sensible keybindings).
* **Panel:** Modernized **tint2** bar (dark `#0e1511` bar, NeoLabs logo launcher button, workspace switcher, clean window tabs, system tray for the NeoAgent icon, CPU/RAM pill, clock).
* **App Launcher:** **Rofi** styled in NeoLabs dark/gold (`Super` / `Alt+Space`).
* **Compositor:** Lightweight **Picom** (subtle shadows and crisp edges; automatically disabled in minimal/software-rendered VM mode if needed).
* **Core Apps:**
  * **Terminal:** `xfce4-terminal` or `alacritty` (NeoLabs dark/gold colorscheme)
  * **File Manager:** `pcmanfm` with **Papirus-Dark** icon theme + matching NeoLabs dark GTK3/GTK4 theme
  * **Notifications:** `dunst` (minimal dark/gold toasts)
  * **Wallpaper:** Custom NeoLabs dark-forest minimalist wallpaper
  * **Browser:** Chromium / Google Chrome (with sandbox working via unprivileged user namespaces)

### Display Model
* **Default:** Single physical X11 desktop (`:0`) — directly operated by the NeoAgent desktop app and immediately visible in VM consoles or monitors.
* **Optional Toggle:** Per-session virtual displays (`Xvnc` + `noVNC`) for users who want to run multiple concurrent CLI coding agents in isolated virtual screens or view the desktop from a browser.

---

## 4. Agent-First System Configuration

* **Passwordless `sudo`:** Main user has `NOPASSWD: ALL` in `/etc/sudoers.d/neoagent-os`.
* **Relaxed Polkit:** Removes interactive GUI password prompts that stall autonomous agents.
* **Kernel & Resource Limits (`/etc/sysctl.d/90-neoagent.conf`, `/etc/security/limits.d/90-neoagent.conf`):**
  * Unprivileged user namespaces enabled (`kernel.apparmor_restrict_unprivileged_userns=0`) so Chromium, Playwright, and Electron run cleanly.
  * Raised `fs.inotify.max_user_watches`, `max_user_instances`, and `nofile` limits for dev servers and large repos.
  * Auto-reboot on kernel panic (`kernel.panic=10`).
* **Disk-Backed `/tmp`:** Avoids out-of-memory crashes when agents write large build artifacts or media to `/tmp`.
* **Always-On Power Policy:** Sleep, suspend, hibernate, lid-close sleep, and X11 DPMS screen blanking disabled by default.
* **SSH Enabled by Default:**
  * OpenSSH server enabled out of the box.
  * Generates a strong **random per-build SSH password** (displayed clearly at the end of the installer and saved locally to a credentials summary — never a hardcoded global password).
  * Optional SSH public key import (local `~/.ssh/*.pub` or GitHub `https://github.com/<user>.keys`).
* **Optional Tailscale:** Supports one-time Tailscale auth keys for instant remote access.
* **Self-Documenting Box:** `/etc/neoagent-os/AGENTS.md` describes installed tools, display environment, permissions, and conventions so any agent on the machine immediately knows how to operate it.

---

## 5. NeoAgent Desktop App Integration

* **Desktop App Only (Non-Server):** Installs the NeoAgent Flutter Linux desktop app (`neoagent-linux-<arch>-<version>.deb`) and its dependencies (`libgtk-3-0t64`, `libkeybinder-3.0-0`, `libayatana-appindicator3-1`, `xdotool`, `gnome-screenshot`).
* **Channel Selection:** Users choose **Stable** or **Beta** releases from `NeoLabs-Systems/NeoAgent`.
* **Baked at Build Time:** The installer fetches the latest `.deb` from GitHub Releases and bakes it into the ISO so the app is ready immediately on boot (even offline).
* **Optional Auto-Updater:** A toggleable systemd user service/timer (`neoagent-app-update.timer`) checks `NeoLabs-Systems/NeoAgent` GitHub Releases on the chosen channel and updates the `.deb` cleanly.
* **Direct NeoAgent Login in the Installer (Zero In-OS Setup):**
  * During ISO configuration, the user can optionally sign into their NeoAgent server (URL + username/password, with 2FA support).
  * The installer authenticates directly against the server's `/api/auth/login` endpoint on the host machine and obtains a **session cookie** — the raw NeoAgent password is **never** written to the ISO.
  * The installer pre-seeds:
    * `~/.local/share/com.neoagent.neoagent/shared_preferences.json` (`backend_url`, `username`, session backend URL, `desktop.keepRunningOnClose`, `startAtLogin`, and pre-granted "This device" permissions: Screen, Mouse & Keyboard, Workspace files, Commands & apps).
    * `~/.config/com.neoagent.neoagent/flutter_secure_storage.ini` (the session cookie under `[secure_storage]`).
  * On first boot, NeoAgent auto-starts on `:0`, already authenticated and connected to the user's server.

---

## 6. Curated Agent Toolbelt (Selectable in Installer)

* **Always Included (Core):** `git`, `gh`, `curl`, `wget`, `ripgrep`, `fd-find`, `jq`, `tmux`, `btop`, `sqlite3`, `unzip`, `rsync`, `openssh-server`, `xdotool`, `gnome-screenshot`, `xclip`, `ca-certificates`.
* **Toggleable Profiles:**
  * **Browsers & Automation:** Chromium / Google Chrome + Playwright system dependencies.
  * **Media & OCR:** `ffmpeg`, `imagemagick`, `tesseract-ocr`.
  * **Languages & Runtimes:** Node.js (`pnpm`, `bun`), Python (`uv`), Go, Rust, `build-essential`.
  * **Containers:** Docker Engine + Compose.
  * **Extra CLI Agents:** Claude Code, Codex, OpenCode, Gemini CLI.

---

## 7. Boot & Install Modes (Configurable in Installer)

1. **Unattended Auto-Install (Recommended Default):**
   * Boots straight into Ubuntu `autoinstall` with zero prompts.
   * **Safety Guard:** Automatically installs only onto an empty internal disk; if existing partitions/filesystems are detected, it halts and shows the disk name unless the user explicitly selects the **ERASE & Install** GRUB entry.
2. **Interactive / GRUB-Menu Mode (Optional):**
   * Presents a branded NeoLabs GRUB menu with choices (e.g., *Install NeoAgent OS*, *ERASE Disk & Install NeoAgent OS*, *Rescue Shell*) and configurable boot timeout.

---

## 8. Portable Cross-Platform Go Installer App

Rather than a browser-only page (which cannot natively repack 3 GB ISOs or flash raw USB block devices), the installer is a **portable, single-binary Go desktop application** for **macOS (`arm64`, `amd64`)**, **Linux (`amd64`, `arm64`)**, and **Windows (`amd64`, `arm64`)**.

### Tech Stack
* **Go** backend (ISO download with resume + SHA256 verification, GitHub Releases fetching for NeoAgent & NeoAgent OS assets, NeoAgent `/api/auth/login` token exchange, ISO repacking, raw USB flashing + byte-for-byte verification).
* **Wails v2** (or embedded native webview) frontend styled with the exact NeoLabs dark-forest/gold design system — compiles to a portable executable per platform with no runtime installer needed.
* **Assumes Public Repo:** Fetches OS overlay/layer/release metadata from `https://github.com/NeoLabs-Systems/NeoAgent-OS` (public release URLs) and NeoAgent `.deb` packages from `https://github.com/NeoLabs-Systems/NeoAgent`.

### Installer Wizard Flow
1. **Target & Mode:** Architecture (`amd64` / `arm64`), Target profile (VM vs. Bare Metal), Boot mode (Unattended Recommended vs. GRUB Menu).
2. **Hardware & Bloat Toggles:** GPU driver profile, audio, Wi-Fi/BT firmware, optional virtual displays (`Xvnc`).
3. **System & Access:** Hostname, username, timezone, keyboard layout, SSH keys + auto-generated SSH password preview, Wi-Fi credentials, optional Tailscale auth key.
4. **NeoAgent Setup:** Channel (`Stable` / `Beta`), optional Auto-Updater toggle, optional **direct NeoAgent Login** (Server URL, credentials/2FA → session cookie) + pre-grant desktop permissions.
5. **Toolbelt Selection:** Checkboxes for Browsers, Languages, Media/OCR, Docker, and extra CLI agents.
6. **Build ISO:** Shows live progress (download/cache base ISO → fetch NeoAgent `.deb` → assemble overlay & autoinstall → build hybrid `.iso` → display credentials summary & ISO path).
7. **Optional USB Flash:** Lists external removable drives with model & size, requires explicit confirmation, writes the ISO, and verifies the write.

### Automated Releases (GitHub Actions)
* A dedicated workflow (`.github/workflows/release-installer.yml`) triggers on every change to `installer/` (push to `main` or tag):
  * Builds portable binaries for **macOS (arm64, amd64)**, **Linux (amd64, arm64)**, and **Windows (amd64, arm64)**.
  * Publishes them directly to **GitHub Releases** with SHA256 checksums.

---

## 9. Repository Layout

```text
NeoAgent-OS/
├── .github/
│   └── workflows/
│       ├── release-installer.yml   # Builds & releases portable Go installer apps on every change
│       ├── build-layer.yml         # Builds optional pre-baked package layers for fast first-boot
│       └── test-vm.yml             # Automated QEMU boot & smoke test
├── installer/                      # Portable Go desktop installer app (Wails + NeoLabs UI)
│   ├── cmd/
│   ├── internal/
│   │   ├── iso/                    # Base ISO download, checksum, xorriso/ISO repacking
│   │   ├── neoagent/               # GitHub release fetcher + /api/auth/login session seeder
│   │   ├── flash/                  # Cross-platform USB detection, flashing & verification
│   │   └── config/                 # Schema, validation, SSH password generator
│   └── frontend/                   # NeoLabs-branded wizard UI
├── os/
│   ├── autoinstall/                # Ubuntu 26.04 autoinstall templates, early/late scripts, GRUB
│   ├── overlay/                    # Root filesystem overlay (/etc, /usr/local, systemd units)
│   ├── branding/                   # GRUB theme, Plymouth splash, Openbox, tint2, Rofi, GTK, wallpapers
│   └── packages/                   # Modular package profiles (core, gpu, audio, dev, browsers, agents)
├── scripts/                        # Local QEMU VM test runner, layer builder, neoagent-doctor
├── docs/                           # User guide, VM guide, security model, AGENTS.md
├── PLAN.md
└── README.md
```

---

## 10. Implementation Phases

* **Phase 1 — OS Core & Overlay:** Ubuntu 26.04 minimal autoinstall pipeline, `early.sh`/`late.sh` disk safety, first-boot provisioning, agent-first sysctl/sudo/polkit/SSH tuning, and QEMU VM smoke testing.
* **Phase 2 — NeoLabs Desktop & Branding:** Polished Openbox + tint2 + Rofi + Picom + Dunst + dark GTK/Papirus theme, GRUB/Plymouth splash, autologin, and NeoLabs wallpaper.
* **Phase 3 — NeoAgent Integration:** Automated `.deb` fetching (Stable/Beta), optional auto-updater timer, and pre-seeded login + device permissions (`shared_preferences.json` + `flutter_secure_storage.ini`).
* **Phase 4 — Portable Go Desktop Installer & CI Releases:** Cross-platform Go desktop wizard (ISO builder + USB flasher + NeoAgent login UI) and GitHub Actions workflow publishing portable binaries on every change.
* **Phase 5 — Multi-Arch & NeoAgent Cloud VM Replacement:** ARM64 ISO pipeline (once `NeoLabs-Systems/NeoAgent` publishes Linux ARM64 `.deb` builds) and a streamlined headless/QEMU image export to replace NeoAgent's built-in installable VM.
