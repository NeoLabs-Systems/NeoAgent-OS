//go:build cgo

package ui

import (
	"context"
	_ "embed"
	"runtime"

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
	defer w.Destroy()

	applyWindowIcon(appIconPNG)
	w.SetTitle("NeoLabs OS Installer")
	w.SetSize(880, 740, webview.HintNone)
	w.Navigate(url)

	closeWin := func() {
		w.Dispatch(func() {
			w.Terminate()
		})
	}
	if onReady != nil {
		onReady(closeWin)
	}

	go func() {
		<-ctx.Done()
		closeWin()
	}()

	w.Run()
	return nil
}
