#!/bin/sh
# NeoAgent OS early-command: selects the target internal disk and enforces
# empty-disk safety unless `neoagent.erase=1` is explicitly passed on the kernel
# command line (via the ERASE GRUB entry).
set -eu

ERASE=0
if grep -qw 'neoagent.erase=1' /proc/cmdline; then
  ERASE=1
fi

# Collect internal non-removable disks >= 20 GiB (skip USB, loop, rom, ram).
CANDIDATES=""
COUNT=0
BEST_DISK=""
BEST_SIZE=0

for dev in /sys/block/*; do
  name=$(basename "$dev")
  case "$name" in
    loop*|ram*|sr*|fd*|dm-*|md*|zram*) continue ;;
  esac
  [ -f "$dev/removable" ] && [ "$(cat "$dev/removable")" = "1" ] && continue
  # Skip USB transport devices
  if readlink -f "$dev" 2>/dev/null | grep -q '/usb'; then
    continue
  fi
  sectors=$(cat "$dev/size" 2>/dev/null || echo 0)
  # 20 GiB = 41943040 512-byte sectors
  [ "$sectors" -lt 41943040 ] && continue
  COUNT=$((COUNT + 1))
  CANDIDATES="$CANDIDATES /dev/$name"
  if [ "$sectors" -gt "$BEST_SIZE" ]; then
    BEST_SIZE=$sectors
    BEST_DISK="/dev/$name"
  fi
done

if [ -z "$BEST_DISK" ]; then
  echo "NeoAgent OS: No internal disk >= 20 GiB found." >&2
  exit 1
fi

# Check whether the chosen disk already has partitions or filesystem signatures.
HAS_DATA=0
if blkid -p "$BEST_DISK" >/dev/null 2>&1; then
  HAS_DATA=1
fi
for part in "${BEST_DISK}"*[0-9]; do
  [ -b "$part" ] && HAS_DATA=1
done

if [ "$HAS_DATA" -eq 1 ]; then
  if [ "$ERASE" -ne 1 ]; then
    echo "NeoAgent OS: Refusing to overwrite non-empty disk $BEST_DISK." >&2
    echo "Reboot and select 'ERASE Disk & Install NeoAgent OS' in the boot menu." >&2
    exit 1
  fi
  if [ "$COUNT" -gt 1 ]; then
    echo "NeoAgent OS: ERASE mode requires exactly one internal disk (found $COUNT:$CANDIDATES)." >&2
    echo "Disconnect extra drives before using ERASE mode." >&2
    exit 1
  fi
fi

echo "NeoAgent OS: Selected target disk $BEST_DISK (erase=$ERASE)"
sed -i "s|@DISK@|$BEST_DISK|g" /autoinstall.yaml
