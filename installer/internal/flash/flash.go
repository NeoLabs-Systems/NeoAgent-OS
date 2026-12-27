package flash

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
)

// USBDrive represents an external removable USB block device.
type USBDrive struct {
	Device string `json:"device"` // e.g. /dev/disk4, /dev/sdb, \\.\PhysicalDrive2
	Model  string `json:"model"`
	Size   string `json:"size"`
}

// ListExternalUSBDrives lists only external removable USB drives so internal OS
// disks are never offered as flash targets.
func ListExternalUSBDrives(ctx context.Context) ([]USBDrive, error) {
	switch runtime.GOOS {
	case "darwin":
		return listDarwinDrives(ctx)
	case "linux":
		return listLinuxDrives(ctx)
	case "windows":
		return listWindowsDrives(ctx)
	default:
		return nil, fmt.Errorf("USB drive detection not supported on %s", runtime.GOOS)
	}
}

func listDarwinDrives(ctx context.Context) ([]USBDrive, error) {
	out, err := exec.CommandContext(ctx, "diskutil", "list", "external", "physical").Output()
	if err != nil {
		return nil, err
	}
	var drives []USBDrive
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "/dev/disk") {
			dev := strings.Fields(line)[0]
			info, _ := exec.CommandContext(ctx, "diskutil", "info", dev).Output()
			model, size := "External Drive", ""
			for _, il := range strings.Split(string(info), "\n") {
				if strings.Contains(il, "Device / Media Name:") {
					model = strings.TrimSpace(strings.SplitN(il, ":", 2)[1])
				}
				if strings.Contains(il, "Disk Size:") {
					size = strings.TrimSpace(strings.SplitN(il, ":", 2)[1])
				}
			}
			drives = append(drives, USBDrive{Device: dev, Model: model, Size: size})
		}
	}
	return drives, nil
}

func listLinuxDrives(ctx context.Context) ([]USBDrive, error) {
	out, err := exec.CommandContext(ctx, "lsblk", "-J", "-d", "-o", "NAME,TRAN,SIZE,MODEL,RM").Output()
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Blockdevices []struct {
			Name  string `json:"name"`
			Tran  string `json:"tran"`
			Size  string `json:"size"`
			Model string `json:"model"`
			RM    any    `json:"rm"`
		} `json:"blockdevices"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return nil, err
	}
	var drives []USBDrive
	for _, d := range parsed.Blockdevices {
		if strings.EqualFold(d.Tran, "usb") {
			drives = append(drives, USBDrive{
				Device: "/dev/" + d.Name,
				Model:  strings.TrimSpace(d.Model),
				Size:   d.Size,
			})
		}
	}
	return drives, nil
}

func listWindowsDrives(ctx context.Context) ([]USBDrive, error) {
	ps := `Get-Disk | Where-Object { $_.BusType -eq 'USB' } | Select-Object Number,FriendlyName,Size | ConvertTo-Json -Compress`
	out, err := exec.CommandContext(ctx, "powershell", "-NoProfile", "-Command", ps).Output()
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(out)
	if len(trimmed) == 0 {
		return nil, nil
	}
	type winDisk struct {
		Number       int    `json:"Number"`
		FriendlyName string `json:"FriendlyName"`
		Size         int64  `json:"Size"`
	}
	var items []winDisk
	if trimmed[0] == '[' {
		_ = json.Unmarshal(trimmed, &items)
	} else {
		var single winDisk
		if err := json.Unmarshal(trimmed, &single); err == nil {
			items = []winDisk{single}
		}
	}
	var drives []USBDrive
	for _, d := range items {
		drives = append(drives, USBDrive{
			Device: fmt.Sprintf(`\\.\PhysicalDrive%d`, d.Number),
			Model:  d.FriendlyName,
			Size:   fmt.Sprintf("%.1f GB", float64(d.Size)/1e9),
		})
	}
	return drives, nil
}

// FlashISO writes isoPath to a verified external USB drive.
func FlashISO(ctx context.Context, isoPath, device string) error {
	// Safety check: confirm target is still in the external USB list.
	drives, err := ListExternalUSBDrives(ctx)
	if err != nil {
		return fmt.Errorf("verify USB drive: %w", err)
	}
	found := false
	for _, d := range drives {
		if d.Device == device {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("refusing to flash %q: not listed as an external USB drive", device)
	}

	switch runtime.GOOS {
	case "darwin":
		if out, err := exec.CommandContext(ctx, "diskutil", "unmountDisk", device).CombinedOutput(); err != nil {
			return fmt.Errorf("unmount %s: %w (%s)", device, err, string(out))
		}
		rawDev := strings.Replace(device, "/dev/disk", "/dev/rdisk", 1)
		script := fmt.Sprintf(`do shell script "dd if=%q of=%q bs=4m status=progress && sync" with administrator privileges`, isoPath, rawDev)
		if out, err := exec.CommandContext(ctx, "osascript", "-e", script).CombinedOutput(); err != nil {
			return fmt.Errorf("flash %s: %w (%s)", device, err, string(out))
		}
		_ = exec.CommandContext(ctx, "diskutil", "eject", device).Run()
		return nil
	case "linux":
		cmd := exec.CommandContext(ctx, "pkexec", "dd", "if="+isoPath, "of="+device, "bs=4M", "oflag=sync", "status=progress")
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("flash %s: %w (%s)", device, err, string(out))
		}
		return nil
	default:
		return fmt.Errorf("direct USB flashing on %s: use Rufus or balenaEtcher with %s", runtime.GOOS, isoPath)
	}
}
