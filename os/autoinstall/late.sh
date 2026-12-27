#!/bin/sh
# NeoAgent OS late-command: installs the root overlay, branding assets, user
# SSH keys, pre-fetched NeoAgent .deb, optional pre-seeded NeoAgent auth, and
# enables the first-boot provisioner.
set -eu

TARGET=/target
CDROM=/cdrom/neolabs

# 1. Copy OS root overlay
if [ -d "$CDROM/overlay" ]; then
  cp -a "$CDROM/overlay/." "$TARGET/"
fi

# 2. Copy NeoLabs branding assets into /usr/share/neoagent-os
if [ -d "$CDROM/branding" ]; then
  mkdir -p "$TARGET/usr/share/neoagent-os/branding"
  cp -a "$CDROM/branding/." "$TARGET/usr/share/neoagent-os/branding/"
fi

# 3. Copy profile configuration & optional secrets (Wi-Fi, Tailscale, NeoAgent seed)
mkdir -p "$TARGET/etc/neoagent-os"
chmod 0700 "$TARGET/etc/neoagent-os"
if [ -f "$CDROM/profile.env" ]; then
  cp "$CDROM/profile.env" "$TARGET/etc/neoagent-os/profile.env"
  chmod 0600 "$TARGET/etc/neoagent-os/profile.env"
fi

# 4. Stage baked NeoAgent .deb if present on the ISO
if ls "$CDROM"/neoagent-*.deb >/dev/null 2>&1; then
  mkdir -p "$TARGET/var/cache/neoagent-os"
  cp "$CDROM"/neoagent-*.deb "$TARGET/var/cache/neoagent-os/"
fi

# 5. Stage optional pre-authenticated NeoAgent & GitHub seed files
if [ -d "$CDROM/neoagent-seed" ]; then
  mkdir -p "$TARGET/etc/neoagent-os/neoagent-seed"
  cp -a "$CDROM/neoagent-seed/." "$TARGET/etc/neoagent-os/neoagent-seed/"
  chmod -R go= "$TARGET/etc/neoagent-os/neoagent-seed"
fi
if [ -d "$CDROM/gh-seed" ]; then
  mkdir -p "$TARGET/etc/neoagent-os/gh-seed"
  cp -a "$CDROM/gh-seed/." "$TARGET/etc/neoagent-os/gh-seed/"
  chmod -R go= "$TARGET/etc/neoagent-os/gh-seed"
fi

# 6. Load username from profile.env
USERNAME="neo"
if [ -f "$TARGET/etc/neoagent-os/profile.env" ]; then
  # shellcheck disable=SC1091
  . "$TARGET/etc/neoagent-os/profile.env"
fi

# 7. Grant passwordless sudo to the primary user
mkdir -p "$TARGET/etc/sudoers.d"
printf '%s ALL=(ALL) NOPASSWD: ALL\n' "$USERNAME" > "$TARGET/etc/sudoers.d/90-neoagent-os"
chmod 0440 "$TARGET/etc/sudoers.d/90-neoagent-os"

# 8. Install optional SSH authorized_keys
if [ -s "$CDROM/authorized_keys" ]; then
  USER_HOME="$TARGET/home/$USERNAME"
  mkdir -p "$USER_HOME/.ssh"
  cp "$CDROM/authorized_keys" "$USER_HOME/.ssh/authorized_keys"
  chmod 0700 "$USER_HOME/.ssh"
  chmod 0600 "$USER_HOME/.ssh/authorized_keys"
  chroot "$TARGET" chown -R "$USERNAME:$USERNAME" "/home/$USERNAME/.ssh"
fi

# 9. Configure tty1 autologin (zero login screen)
mkdir -p "$TARGET/etc/systemd/system/getty@tty1.service.d"
cat > "$TARGET/etc/systemd/system/getty@tty1.service.d/autologin.conf" <<EOF
[Service]
ExecStart=
ExecStart=-/sbin/agetty --autologin ${USERNAME} --noclear %I \$TERM
EOF

# 10. Enable first-boot provisioning service
chmod +x "$TARGET/usr/local/sbin/neoagent-firstboot" \
         "$TARGET/usr/local/bin/neoagent-app-update" \
         "$TARGET/usr/local/bin/neoagent-launch" \
         "$TARGET/usr/local/bin/neoagent-doctor" 2>/dev/null || true
chroot "$TARGET" systemctl enable neoagent-firstboot.service
