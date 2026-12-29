// Package vm is everything pouch asks of a virtual machine tool. The
// server only knows the VM interface, so the tool behind it can be swapped
// without touching anything else.
package vm

import (
	"context"
	"io"
)

// Spec is what a new box should look like.
type Spec struct {
	Name     string
	SSHPort  int // port on this machine's loopback that reaches the box's sshd
	CPUs     int
	MemoryMB int
	DiskGB   int
}

type VM interface {
	// HasImage reports whether the box image with this tag has been built.
	HasImage(ctx context.Context, tag string) (bool, error)
	// BuildImage unpacks the archive (a tar of the image folder) in a fresh
	// Debian machine, runs its setup.sh there, and keeps the result as the
	// image new boxes start from.
	BuildImage(ctx context.Context, tag string, archive []byte, log io.Writer) error

	// Create makes and starts a box from the image.
	Create(ctx context.Context, spec Spec, imageTag string) error
	// Copy makes and starts a box with the same disk as source, which must
	// be stopped.
	Copy(ctx context.Context, source string, spec Spec) error
	// Export writes a stopped box's disk to an archive file.
	Export(ctx context.Context, name, path string) error
	// Import makes and starts a box from an archive written by Export.
	Import(ctx context.Context, path string, spec Spec) error

	Start(ctx context.Context, name string) error
	Stop(ctx context.Context, name string) error
	Remove(ctx context.Context, name string) error
	// Running lists every box that has a disk, by name, with whether it
	// is running now.
	Running(ctx context.Context) (map[string]bool, error)
	// Exec runs a command as root inside a running box and returns its
	// output. stdin may be empty.
	Exec(ctx context.Context, name, stdin string, command ...string) (string, error)
}
