# NeoAgent OS — Agent Environment Guide

You are running on **NeoAgent OS**, a lightweight Ubuntu 26.04 X11 desktop built specifically for autonomous agents.

## Key Facts
- **Permissions:** Passwordless `sudo` is enabled for the primary user; Polkit GUI auth dialogs are disabled.
- **Desktop:** X11 (Xorg) on `DISPLAY=:0` with Openbox + tint2 + Rofi.
  - Mouse/keyboard automation: `xdotool`
  - Screen capture: `gnome-screenshot` / `scrot`
  - Clipboard: `xclip` / `xsel`
- **NeoAgent:** Installed at `/opt/neoagent` (`neoagent` in PATH) and auto-started on `:0`.
- **Sandboxes:** Unprivileged user namespaces are enabled (`kernel.apparmor_restrict_unprivileged_userns=0`), so Chromium, Playwright, and Electron run cleanly.
- **Always-On:** Suspend, hibernation, lid-switch sleep, and X11 DPMS screen blanking are disabled.
- **Storage:** `/tmp` is disk-backed (not RAM-limited).
- **Packages:** `snapd` is disabled; use `apt-get` or language package managers (`uv`, `pnpm`, `bun`, `cargo`, `go`) freely if you need additional tools.
- **Diagnostics:** Run `neoagent-doctor` to inspect system health, display state, and NeoAgent status.
