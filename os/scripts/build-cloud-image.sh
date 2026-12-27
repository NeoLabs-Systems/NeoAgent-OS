#!/usr/bin/env bash
# NeoAgent OS — Prebuilt Cloud / QEMU VM Image Builder (zero secrets, zero login)
#
# Builds a clean, generic, cloud-init-ready NeoAgent OS .qcow2 image for amd64
# or arm64 from the official Ubuntu 26.04 LTS cloud image. No user accounts,
# passwords, SSH keys, or NeoAgent session tokens are baked in; the hypervisor
# (such as NeoAgent's built-in QEMU runtime or Proxmox cloud-init) injects
# per-instance configuration on first boot via NoCloud seed.
#
# Usage: sudo os/scripts/build-cloud-image.sh <amd64|arm64> <output.qcow2>
set -euo pipefail

ARCH="${1:-amd64}"
OUT_FILE="${2:-neoagent-os-vm-${ARCH}.qcow2}"

case "$ARCH" in
  amd64|arm64) ;;
  *)
    echo "Unsupported architecture: $ARCH (expected amd64 or arm64)" >&2
    exit 1
    ;;
esac

if [ "$(id -u)" -ne 0 ]; then
  echo "This script must run as root (for qemu-nbd and chroot)." >&2
  exit 1
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
OVERLAY_DIR="$REPO_ROOT/os/overlay"
BRANDING_DIR="$REPO_ROOT/os/branding"

WORK_DIR="$(mktemp -d /tmp/neoagent-os-vm-build.XXXXXX)"
MOUNT_DIR="$WORK_DIR/mnt"
NBD_DEV="/dev/nbd0"
BASE_URL="https://cloud-images.ubuntu.com/resolute/current/resolute-server-cloudimg-${ARCH}.img"
RAW_IMG="$WORK_DIR/base.qcow2"

cleanup() {
  set +e
  for mp in dev/pts dev proc sys run; do
    if mountpoint -q "$MOUNT_DIR/$mp" 2>/dev/null; then
      umount -lf "$MOUNT_DIR/$mp"
    fi
  done
  if mountpoint -q "$MOUNT_DIR" 2>/dev/null; then
    umount -lf "$MOUNT_DIR"
  fi
  qemu-nbd --disconnect "$NBD_DEV" >/dev/null 2>&1 || true
  rm -rf "$WORK_DIR"
}
trap cleanup EXIT

echo "=== Building NeoAgent OS VM image ($ARCH) ==="
echo "Downloading Ubuntu 26.04 cloud image ($ARCH)..."
curl -fL --retry 3 --retry-delay 5 -o "$RAW_IMG" "$BASE_URL"

# Expand virtual disk so packages & desktop tools fit comfortably during build
# (qemu-img convert -c shrinks it back down to only allocated compressed blocks).
qemu-img resize "$RAW_IMG" 10G

modprobe nbd max_part=16
qemu-nbd --connect="$NBD_DEV" "$RAW_IMG"
partprobe "$NBD_DEV" || true
sleep 2

# Ubuntu cloud images place the ext4 root filesystem on partition 1 (/dev/nbd0p1),
# which also matches NeoAgent's direct-boot kernel cmdline (root=/dev/vda1).
ROOT_PART="${NBD_DEV}p1"
if [ ! -b "$ROOT_PART" ]; then
  echo "Expected root partition $ROOT_PART not found:" >&2
  lsblk "$NBD_DEV" >&2 || true
  exit 1
fi

# Grow partition 1 + ext4 filesystem inside the image before installing packages
growpart "$NBD_DEV" 1 || true
e2fsck -fy "$ROOT_PART" || true
resize2fs "$ROOT_PART"

mkdir -p "$MOUNT_DIR"
mount "$ROOT_PART" "$MOUNT_DIR"

# Bind system filesystems + DNS for chroot apt operations
mount --bind /dev "$MOUNT_DIR/dev"
mount --bind /dev/pts "$MOUNT_DIR/dev/pts"
mount -t proc proc "$MOUNT_DIR/proc"
mount -t sysfs sysfs "$MOUNT_DIR/sys"
mount -t tmpfs tmpfs "$MOUNT_DIR/run"

RESOLV_BACKUP=""
if [ -L "$MOUNT_DIR/etc/resolv.conf" ] || [ -f "$MOUNT_DIR/etc/resolv.conf" ]; then
  RESOLV_BACKUP="$WORK_DIR/resolv.conf.orig"
  cp -a "$MOUNT_DIR/etc/resolv.conf" "$RESOLV_BACKUP"
  rm -f "$MOUNT_DIR/etc/resolv.conf"
fi
cp /etc/resolv.conf "$MOUNT_DIR/etc/resolv.conf"

# Copy NeoAgent OS overlay & branding into image
echo "Copying NeoAgent OS overlay and branding..."
install -d -m 0755 \
  "$MOUNT_DIR/etc/apt/preferences.d" \
  "$MOUNT_DIR/etc/sysctl.d" \
  "$MOUNT_DIR/etc/security/limits.d" \
  "$MOUNT_DIR/etc/polkit-1/rules.d" \
  "$MOUNT_DIR/etc/neoagent-os" \
  "$MOUNT_DIR/etc/opt/chrome/policies/managed" \
  "$MOUNT_DIR/etc/chromium/policies/managed" \
  "$MOUNT_DIR/etc/modules-load.d" \
  "$MOUNT_DIR/usr/share/neoagent-os/branding" \
  "$MOUNT_DIR/usr/local/bin"

cp -a "$OVERLAY_DIR/etc/apt/preferences.d/no-snapd" "$MOUNT_DIR/etc/apt/preferences.d/no-snapd"
cp -a "$OVERLAY_DIR/etc/sysctl.d/90-neoagent.conf" "$MOUNT_DIR/etc/sysctl.d/90-neoagent.conf"
cp -a "$OVERLAY_DIR/etc/security/limits.d/90-neoagent.conf" "$MOUNT_DIR/etc/security/limits.d/90-neoagent.conf"
cp -a "$OVERLAY_DIR/etc/polkit-1/rules.d/49-neoagent-nopasswd.rules" "$MOUNT_DIR/etc/polkit-1/rules.d/49-neoagent-nopasswd.rules"
cp -a "$OVERLAY_DIR/etc/neoagent-os/AGENTS.md" "$MOUNT_DIR/etc/neoagent-os/AGENTS.md"
cp -a "$OVERLAY_DIR/etc/opt/chrome/policies/managed/neoagent-os.json" "$MOUNT_DIR/etc/opt/chrome/policies/managed/neoagent-os.json"
cp -a "$OVERLAY_DIR/etc/chromium/policies/managed/neoagent-os.json" "$MOUNT_DIR/etc/chromium/policies/managed/neoagent-os.json"
cp -a "$OVERLAY_DIR/usr/local/bin/neoagent-doctor" "$MOUNT_DIR/usr/local/bin/neoagent-doctor"
cp -a "$OVERLAY_DIR/usr/local/bin/neoagent-launch" "$MOUNT_DIR/usr/local/bin/neoagent-launch"
chmod 0755 "$MOUNT_DIR/usr/local/bin/neoagent-doctor" "$MOUNT_DIR/usr/local/bin/neoagent-launch"

cp -a "$BRANDING_DIR/." "$MOUNT_DIR/usr/share/neoagent-os/branding/"

# Ensure DRM + paravirtual KVM modules load cleanly on boot
cat > "$MOUNT_DIR/etc/modules-load.d/neoagent-vm.conf" <<'MODS'
virtio_gpu
bochs
virtio_balloon
virtio_rng
qemu_fw_cfg
MODS

# Provision packages & branding inside chroot (zero secrets / zero user accounts)
echo "Provisioning NeoAgent OS packages inside chroot..."
chroot "$MOUNT_DIR" /usr/bin/env DEBIAN_FRONTEND=noninteractive ARCH="$ARCH" bash -s <<'CHROOT_EOF'
set -euo pipefail

# Remove snapd cleanly
apt-get purge -y snapd 2>/dev/null || true
rm -rf /snap /var/snap /var/lib/snapd /var/cache/snapd

# Mask sleep targets so VM never suspends
systemctl mask sleep.target suspend.target hibernate.target hybrid-sleep.target || true

# Install core NeoAgent OS desktop, agent runtime tools, and VM guest tools
apt-get update
apt-get install -y --no-install-recommends \
  at-spi2-core ca-certificates curl wget gnupg git jq ripgrep fd-find \
  tmux btop sqlite3 unzip zip rsync htop nftables openssh-client sudo \
  python3 python3-pip python3-pyatspi python3-venv python-is-python3 \
  xclip xsel xdotool wmctrl scrot gnome-screenshot \
  dbus-x11 xserver-xorg-core xserver-xorg-input-libinput xserver-xorg-video-fbdev \
  xinit x11-xserver-utils lightdm lightdm-gtk-greeter \
  openbox obconf tint2 rofi dunst feh pcmanfm xfce4-terminal lxterminal mousepad \
  papirus-icon-theme fonts-jetbrains-mono fonts-dejavu-core librsvg2-bin \
  libgles2 libegl1 libgl1-mesa-dri \
  qemu-guest-agent spice-vdagent zram-tools polkitd pkexec

# Ensure DRM kernel modules (virtio_gpu / bochs) are available for QEMU scanout
KVER="$(ls -1 /lib/modules | sort -V | tail -n 1 || true)"
if [ -n "$KVER" ] && [ ! -d "/lib/modules/$KVER/kernel/drivers/gpu/drm/virtio" ]; then
  apt-get install -y --no-install-recommends "linux-modules-extra-${KVER}" || \
    apt-get install -y --no-install-recommends linux-image-generic || true
fi

# Install Node.js 24 LTS (matches NeoAgent runtime expectation so first boot is instant)
if ! command -v node >/dev/null 2>&1 || ! node -e "process.exit(Number(process.versions.node.split('.')[0]) >= 24 ? 0 : 1)"; then
  curl -fsSL https://deb.nodesource.com/setup_24.x | bash -
  apt-get install -y --no-install-recommends nodejs
fi

# Install GitHub CLI (gh)
install -m 0755 -d /etc/apt/keyrings
curl -fsSL https://cli.github.com/packages/githubcli-archive-keyring.gpg \
  -o /etc/apt/keyrings/githubcli-archive-keyring.gpg
chmod go+r /etc/apt/keyrings/githubcli-archive-keyring.gpg
echo "deb [arch=${ARCH} signed-by=/etc/apt/keyrings/githubcli-archive-keyring.gpg] https://cli.github.com/packages stable main" \
  > /etc/apt/sources.list.d/github-cli.list
apt-get update
apt-get install -y --no-install-recommends gh || true

# Install Google Chrome on amd64 (with zero-setup policies) or Chromium on arm64
if [ "$ARCH" = "amd64" ]; then
  curl -fsSL https://dl.google.com/linux/linux_signing_key.pub \
    | gpg --dearmor --yes -o /etc/apt/keyrings/google-chrome.gpg
  chmod go+r /etc/apt/keyrings/google-chrome.gpg
  echo "deb [arch=amd64 signed-by=/etc/apt/keyrings/google-chrome.gpg] https://dl.google.com/linux/chrome/deb/ stable main" \
    > /etc/apt/sources.list.d/google-chrome.list
  apt-get update
  apt-get install -y --no-install-recommends google-chrome-stable
  update-alternatives --set x-www-browser /usr/bin/google-chrome-stable 2>/dev/null || true
  # Compatibility symlink so tools invoking `chromium` also find Chrome seamlessly
  ln -sf /usr/bin/google-chrome-stable /usr/local/bin/chromium
else
  apt-get install -y --no-install-recommends chromium || \
    apt-get install -y --no-install-recommends chromium-browser
fi

# Pre-render NeoAgent OS wallpaper SVG -> PNG for crisp zero-overhead rendering
BRANDING="/usr/share/neoagent-os/branding"
if command -v rsvg-convert >/dev/null 2>&1 && [ -f "$BRANDING/wallpaper.svg" ]; then
  rsvg-convert -w 1920 -h 1080 "$BRANDING/wallpaper.svg" -o "$BRANDING/wallpaper.png" || true
fi

# Install NeoAgent OS Openbox theme system-wide
install -d -m 0755 /usr/share/themes/NeoLabs-Dark/openbox-3
[ -f "$BRANDING/openbox/themerc" ] && cp "$BRANDING/openbox/themerc" /usr/share/themes/NeoLabs-Dark/openbox-3/themerc

# Populate /etc/skel so any cloud-init created user inherits NeoAgent OS branding
SKEL="/etc/skel"
install -d -m 0755 \
  "$SKEL/.config/openbox" \
  "$SKEL/.config/tint2" \
  "$SKEL/.config/rofi" \
  "$SKEL/.config/dunst" \
  "$SKEL/.config/pcmanfm/neoagent-os" \
  "$SKEL/.config/libfm" \
  "$SKEL/.config/gtk-3.0" \
  "$SKEL/.config/gtk-4.0" \
  "$SKEL/.config/xfce4/terminal" \
  "$SKEL/.config/google-chrome" \
  "$SKEL/.config/chromium" \
  "$SKEL/Desktop"

[ -f "$BRANDING/openbox/rc.xml" ] && cp "$BRANDING/openbox/rc.xml" "$SKEL/.config/openbox/rc.xml"
[ -f "$BRANDING/openbox/autostart" ] && cp "$BRANDING/openbox/autostart" "$SKEL/.config/openbox/autostart" && chmod +x "$SKEL/.config/openbox/autostart"
[ -f "$BRANDING/openbox/menu.xml" ] && cp "$BRANDING/openbox/menu.xml" "$SKEL/.config/openbox/menu.xml"
[ -f "$BRANDING/tint2/tint2rc" ] && cp "$BRANDING/tint2/tint2rc" "$SKEL/.config/tint2/tint2rc"
[ -f "$BRANDING/rofi/neolabs.rasi" ] && cp "$BRANDING/rofi/neolabs.rasi" "$SKEL/.config/rofi/neolabs.rasi"
[ -f "$BRANDING/dunst/dunstrc" ] && cp "$BRANDING/dunst/dunstrc" "$SKEL/.config/dunst/dunstrc"
[ -f "$BRANDING/pcmanfm/desktop-items-0.conf" ] && cp "$BRANDING/pcmanfm/desktop-items-0.conf" "$SKEL/.config/pcmanfm/neoagent-os/desktop-items-0.conf"
[ -f "$BRANDING/pcmanfm/libfm.conf" ] && cp "$BRANDING/pcmanfm/libfm.conf" "$SKEL/.config/libfm/libfm.conf"
[ -f "$BRANDING/gtk/settings.ini" ] && cp "$BRANDING/gtk/settings.ini" "$SKEL/.config/gtk-3.0/settings.ini"
[ -f "$BRANDING/gtk/settings.ini" ] && cp "$BRANDING/gtk/settings.ini" "$SKEL/.config/gtk-4.0/settings.ini"
[ -f "$BRANDING/terminal/terminalrc" ] && cp "$BRANDING/terminal/terminalrc" "$SKEL/.config/xfce4/terminal/terminalrc"
printf 'configuration {\n  theme: "~/.config/rofi/neolabs.rasi";\n}\n' > "$SKEL/.config/rofi/config.rasi"

# Auto-accept Chrome/Chromium first-run TOS & default browser
touch "$SKEL/.config/google-chrome/First Run" "$SKEL/.config/chromium/First Run"

# Enable guest agent & fstrim cleanly (non-blocking)
systemctl enable qemu-guest-agent 2>/dev/null || true
systemctl enable fstrim.timer 2>/dev/null || true

# Clean caches and scrub all instance-specific state (zero secrets, zero login)
apt-get autoremove -y
apt-get clean
rm -rf /var/lib/apt/lists/* /var/cache/apt/archives/*.deb /tmp/* /var/tmp/*
cloud-init clean --logs --seed || true
truncate -s 0 /etc/machine-id
rm -f /var/lib/dbus/machine-id /etc/ssh/ssh_host_* /root/.bash_history
CHROOT_EOF

# Restore original resolv.conf symlink/file inside image
rm -f "$MOUNT_DIR/etc/resolv.conf"
if [ -n "$RESOLV_BACKUP" ] && [ -e "$RESOLV_BACKUP" ]; then
  cp -a "$RESOLV_BACKUP" "$MOUNT_DIR/etc/resolv.conf"
fi

# Unmount cleanly before compressing
for mp in dev/pts dev proc sys run; do
  umount "$MOUNT_DIR/$mp"
done
umount "$MOUNT_DIR"
qemu-nbd --disconnect "$NBD_DEV"
sleep 1

echo "Compressing final image to $OUT_FILE..."
mkdir -p "$(dirname "$OUT_FILE")"
qemu-img convert -O qcow2 -c "$RAW_IMG" "$OUT_FILE"
ls -lh "$OUT_FILE"
echo "Done: $OUT_FILE"
