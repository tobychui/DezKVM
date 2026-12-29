//go:build linux && cgo

package videnc

/*
#cgo CFLAGS: -O3
#include <stdlib.h>
#include "cedrus_enc.h"
*/
import "C"

import (
	"fmt"
	"io"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// cedrusDevice is an open hardware encoder (cedrus_enc.c).
type cedrusDevice struct {
	enc C.struct_cedrus_enc
}

func openCedrusDevice(path string, width, height, fps int) (*cedrusDevice, error) {
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	d := &cedrusDevice{}
	if ret := C.cedrus_enc_open(&d.enc, cpath, C.uint32_t(width), C.uint32_t(height), C.uint32_t(fps)); ret != 0 {
		return nil, d.fail(ret)
	}
	return d, nil
}

func (d *cedrusDevice) fail(ret C.int) error {
	return fmt.Errorf("hardware encoder: %s: %w", C.GoString(d.enc.step), syscall.Errno(-ret))
}

func (d *cedrusDevice) load(yuv422p []byte) {
	C.cedrus_enc_load(&d.enc, (*C.uint8_t)(unsafe.Pointer(&yuv422p[0])))
}

func (d *cedrusDevice) encode(qp int, key bool) ([]byte, error) {
	var ckey C.int
	if key {
		ckey = 1
	}
	var size C.uint32_t
	if ret := C.cedrus_enc_encode(&d.enc, C.int(qp), ckey, &size); ret != 0 {
		return nil, d.fail(ret)
	}
	return C.GoBytes(unsafe.Pointer(d.enc.out), C.int(size)), nil
}

func (d *cedrusDevice) close() { C.cedrus_enc_close(&d.enc) }

// convertToNV12 runs the pixel conversion on ordinary memory (for tests).
func convertToNV12(yuv422p []byte, width, height, stride, lines int) []byte {
	out := make([]byte, stride*lines*3/2)
	C.cedrus_convert((*C.uint8_t)(unsafe.Pointer(&out[0])), C.uint32_t(stride), C.uint32_t(lines),
		(*C.uint8_t)(unsafe.Pointer(&yuv422p[0])), C.uint32_t(width), C.uint32_t(height))
	return out
}

// growPipe enlarges the kernel buffer of a pipe from 64 KB to 1 MB, so that a
// 4 MB raw frame passes with fewer task switches. Best effort.
func growPipe(r io.Reader) {
	f, ok := r.(*os.File)
	if !ok {
		return
	}
	if conn, err := f.SyscallConn(); err == nil {
		_ = conn.Control(func(fd uintptr) {
			_, _ = unix.FcntlInt(fd, unix.F_SETPIPE_SZ, 1<<20)
		})
	}
}
