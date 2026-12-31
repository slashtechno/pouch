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
	CPUs     int
	MemoryGB int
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

	// Start starts a stopped box with the CPUs and memory in spec, which
	// may differ from what it had before. The size of its disk stays as it
	// is.
	Start(ctx context.Context, spec Spec) error
	// SSHPort is the port on this machine, reachable only from this
	// machine, that leads to the box's SSH server. A free one is picked
	// when the box is made, and another when the box starts if some other
	// program has taken it meanwhile, so ask each time.
	SSHPort(ctx context.Context, name string) (int, error)
	Stop(ctx context.Context, name string) error
	Remove(ctx context.Context, name string) error
	// Running lists every box that has a disk, by name, with whether it
	// is running now.
	Running(ctx context.Context) (map[string]bool, error)
	// Exec runs a command as root inside a running box and returns its
	// output. stdin may be empty.
	Exec(ctx context.Context, name, stdin string, command ...string) (string, error)
}
