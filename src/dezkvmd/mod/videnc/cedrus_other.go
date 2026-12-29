//go:build !linux || !cgo

package videnc

import (
	"errors"
	"io"
)

type cedrusDevice struct{}

func openCedrusDevice(string, int, int, int) (*cedrusDevice, error) {
	return nil, errors.New("this dezkvmd was built without the Allwinner encoder (needs Linux and cgo)")
}

func (*cedrusDevice) load([]byte)                      {}
func (*cedrusDevice) encode(int, bool) ([]byte, error) { return nil, errors.ErrUnsupported }
func (*cedrusDevice) close()                           {}

func growPipe(io.Reader) {}
