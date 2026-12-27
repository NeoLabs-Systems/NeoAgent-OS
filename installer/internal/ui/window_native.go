//go:build cgo

package ui

import (
	"context"
	_ "embed"
	"runtime"
	"sync"

	webview "github.com/webview/webview_go"
)

//go:embed assets/icon.png
var appIconPNG []byte

func init() {
	// Native GUI webviews (macOS Cocoa WKWebView, Linux GTK, Windows WebView2)
	// must run on the main OS thread.
	runtime.LockOSThread()
}

// runNativeWindow opens a standalone native OS desktop window embedding the
// installer UI and blocks until the window is closed or ctx is cancelled.
func runNativeWindow(ctx context.Context, url string, onReady func(closeWin func())) error {
	w := webview.New(false)

	var (
		mu        sync.Mutex
		destroyed bool
		done      = make(chan struct{})
	)

	closeWin := func() {
		mu.Lock()
		if destroyed {
			mu.Unlock()
			return
		}
		w.Dispatch(func() {
			w.Terminate()
		})
		mu.Unlock()
	}

	applyWindowIcon(appIconPNG)
	w.SetTitle("NeoAgent OS Installer")
	w.SetSize(880, 740, webview.HintNone)
	w.Navigate(url)

	if onReady != nil {
		onReady(closeWin)
	}

	go func() {
		select {
		case <-ctx.Done():
			closeWin()
		case <-done:
		}
	}()

	w.Run()

	mu.Lock()
	destroyed = true
	close(done)
	w.Destroy()
	mu.Unlock()
	return nil
}
