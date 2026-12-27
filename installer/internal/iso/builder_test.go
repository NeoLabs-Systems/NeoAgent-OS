package iso

import (
	"regexp"
	"testing"
)

func TestBaseISOChecksumsAreValidSHA256(t *testing.T) {
	hex64 := regexp.MustCompile(`^[0-9a-f]{64}$`)
	for arch, info := range BaseISOs {
		if !hex64.MatchString(info.SHA256) {
			t.Errorf("BaseISOs[%q].SHA256 is not a valid 64-char hex SHA-256: %q (len=%d)", arch, info.SHA256, len(info.SHA256))
		}
	}
}
