//go:build cgo && linux

package ui

/*
#cgo pkg-config: gtk+-3.0
#include <gtk/gtk.h>
#include <stdlib.h>

static void neolabsSetGtkDefaultIcon(const char *path) {
    gtk_window_set_default_icon_from_file(path, NULL);
}
*/
import "C"
import (
	"os"
	"unsafe"
)

func applyWindowIcon(pngBytes []byte) {
	if len(pngBytes) == 0 {
		return
	}
	f, err := os.CreateTemp("", "neoagent-os-icon-*.png")
	if err != nil {
		return
	}
	path := f.Name()
	_, _ = f.Write(pngBytes)
	_ = f.Close()
	defer os.Remove(path)

	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	C.neolabsSetGtkDefaultIcon(cpath)
}
