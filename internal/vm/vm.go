// Package vm is everything pouch asks of what runs the boxes: Podman for
// containers (podman.go), or microsandbox for virtual machines (msb.go). The
// server only knows the VM interface.
package vm

import (
	"context"
	"net"
	"time"
)

const dialTimeout = 5 * time.Second

// MinDiskGB is the smallest disk a box may have. The image alone takes 2 GB.
const MinDiskGB = 8

// Spec is what a new box should look like.
type Spec struct {
	Name     string
	CPUs     int
	MemoryGB int
	DiskGB   int
}

type VM interface {
	// HasImage reports whether an image, named as for "docker pull", is here.
	// digest says which version it has to be; any will do if it is empty.
	HasImage(ctx context.Context, image, digest string) (bool, error)
	// DownloadImage gets the newest version of an image from its registry, and
	// then deletes the one it replaces. If it fails, that one is still here.
	DownloadImage(ctx context.Context, image string) error

	// Create makes and starts a box from an image that is here.
	Create(ctx context.Context, spec Spec, image string) error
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
	// DialSSH connects to the SSH server of a running box.
	DialSSH(ctx context.Context, name string) (net.Conn, error)
	Stop(ctx context.Context, name string) error
	Remove(ctx context.Context, name string) error
	// Running lists every box that has a disk, by name, with whether it
	// is running now.
	Running(ctx context.Context) (map[string]bool, error)
	// Exec runs a command as root inside a running box and returns its
	// output. stdin may be empty.
	Exec(ctx context.Context, name, stdin string, command ...string) (string, error)
}
