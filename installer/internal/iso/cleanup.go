package iso

import (
	"os"
	"path/filepath"
	"strings"
)

// CleanupTemporaryFiles removes any leftover partial downloads (.part) and
// temporary staging directories created by the installer, while preserving
// verified cached base ISOs for fast rebuilds (or removing everything if
// removeCache is true).
func CleanupTemporaryFiles(removeCache bool) {
	cacheDir, err := defaultCacheDir()
	if err == nil {
		if removeCache {
			_ = os.RemoveAll(cacheDir)
		} else if entries, err := os.ReadDir(cacheDir); err == nil {
			for _, e := range entries {
				name := e.Name()
				if strings.HasSuffix(name, ".part") || name == "os-assets" || name == "neoagent-os-assets.tar.gz" {
					_ = os.RemoveAll(filepath.Join(cacheDir, name))
				}
			}
		}
	}

	// Clean any stray neoagent-os-stage-* directories in the OS temp folder.
	tmpDir := os.TempDir()
	if entries, err := os.ReadDir(tmpDir); err == nil {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "neoagent-os-stage-") {
				_ = os.RemoveAll(filepath.Join(tmpDir, e.Name()))
			}
		}
	}
}
