//go:build desktop && cgo && arm64

package desktop

/*
#include <stdint.h>
#include <stdlib.h>
void bs_clear_store(const char *identifier, uintptr_t request);
void bs_set_badge(long long count);
*/
import "C"
import (
	"errors"
	"runtime/cgo"
	"time"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func bindNativeServices(h *Host) {
	h.clearNativeStore = clearWebKitStore
	h.SetBadge = func(count int64) error {
		C.bs_set_badge(C.longlong(count))
		return nil
	}
}

func clearWebKitStore(identifier string) error {
	done := make(chan bool, 1)
	application.InvokeAsync(func() {
		key := C.CString(identifier)
		defer C.free(unsafe.Pointer(key))
		C.bs_clear_store(key, C.uintptr_t(cgo.NewHandle(done)))
	})
	select {
	case ok := <-done:
		if !ok {
			return errors.New("WebKit partition is still in use")
		}
		return nil
	case <-time.After(10 * time.Second):
		return errors.New("WebKit partition removal timed out")
	}
}

//export bsStoreCleared
func bsStoreCleared(request C.uintptr_t, success C.int) {
	h := cgo.Handle(request)
	defer h.Delete()
	h.Value().(chan bool) <- success != 0
}
