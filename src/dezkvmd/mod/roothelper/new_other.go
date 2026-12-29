//go:build !linux

package roothelper

import (
	"errors"
	"os"

	"imuslab.com/dezkvm/dezkvmd/mod/dezkvm/storage"
)

var errLinuxOnly = errors.New("only available on Linux")

type nothing struct{}

// New returns a helper that can do nothing.
func New(string) Helper { return nothing{} }

// Serve is only available on Linux.
func Serve(string) error { return errLinuxOnly }

func (nothing) Mount(string, string) (string, error)                 { return "", errLinuxOnly }
func (nothing) Unmount(string) error                                 { return errLinuxOnly }
func (nothing) Forget(string) error                                  { return errLinuxOnly }
func (nothing) Format(string, string, []storage.PartitionSpec) error { return errLinuxOnly }
func (nothing) OpenDisk(string) (*os.File, error)                    { return nil, errLinuxOnly }
func (nothing) Rescan(string) error                                  { return errLinuxOnly }
func (nothing) Power(string) error                                   { return errLinuxOnly }
func (nothing) KernelLog() (*os.File, error)                         { return nil, errLinuxOnly }
