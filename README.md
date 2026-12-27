# NeoAgent OS

**A lightweight, agent-first Linux desktop operating system by NeoLabs.**

Built on bleeding-edge **Ubuntu 26.04.1 Server (minimal)** with a NeoLabs-branded **X11 + Openbox + tint2 + Rofi** desktop, zero login screen, passwordless `sudo`, SSH enabled by default, and the **NeoAgent Linux Desktop App** pre-installed.

## Features
- **Agent-First Tuning:** Passwordless `sudo`, relaxed Polkit, unprivileged user namespaces enabled (Chromium/Playwright/Electron work out of the box), high `inotify` & file-descriptor limits, sleep/suspend disabled, zero `snapd`.
- **Configurable Hardware Weight:** Choose `Minimal / VM`, `Intel / AMD (Mesa)`, or `NVIDIA` GPU drivers, plus optional Audio, Wi-Fi/BT firmware, Docker, Dev Runtimes, and Virtual Displays (`Xvnc`/`noVNC`).
- **NeoAgent Pre-Installed & Pre-Authenticated:** Bakes the latest `amd64` or `arm64` `.deb` from `NeoLabs-Systems/NeoAgent` GitHub Releases (Stable or Beta), supports optional auto-updates, and lets you sign into your NeoAgent server right inside the installer (seeding only the session cookie — never your raw password).
- **Portable Cross-Platform Go Installer:** Single-binary desktop wizard for macOS, Linux, and Windows (`x64` and `arm64`) that builds bootable hybrid `.iso` images for VMs or bare-metal PCs and optionally flashes USB drives.

## Quick Start (From Source)
```bash
cd installer
go run ./cmd/neoagent-os-installer
```

Headless CLI mode:
```bash
cd installer
go run ./cmd/neoagent-os-installer --headless --config my-config.json
```

See [`PLAN.md`](PLAN.md) for the full architecture and roadmap.
