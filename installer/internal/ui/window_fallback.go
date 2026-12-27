//go:build !cgo

package ui

import (
	"context"
	"os/exec"
	"runtime"
)

// runNativeWindow falls back to opening the system browser when built without CGO.
func runNativeWindow(ctx context.Context, url string, onReady func(closeWin func())) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if onReady != nil {
		onReady(cancel)
	}
	switch runtime.GOOS {
	case "darwin":
		_ = exec.Command("open", url).Start()
	case "linux":
		_ = exec.Command("xdg-open", url).Start()
	case "windows":
		_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	}
	<-ctx.Done()
	return nil
}
