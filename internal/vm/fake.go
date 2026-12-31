package vm

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"strings"
	"sync"
)

// fakeVM pretends to run boxes. It makes the API, the CLI and the tests
// usable on a machine without virtualization (POUCH_VM=fake). Boxes made
// this way cannot be reached over SSH and serve no apps.
type fakeVM struct {
	mu     sync.Mutex
	boxes  map[string]bool // name -> whether it is running
	images map[string]bool
}

func NewFake() VM {
	return &fakeVM{boxes: map[string]bool{}, images: map[string]bool{}}
}

func (f *fakeVM) HasImage(ctx context.Context, tag string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.images[tag], nil
}

func (f *fakeVM) BuildImage(ctx context.Context, tag string, archive []byte, log io.Writer) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.images[tag] = true
	return nil
}

func (f *fakeVM) add(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, exists := f.boxes[name]; exists {
		return fmt.Errorf("box %s already exists", name)
	}
	f.boxes[name] = true
	return nil
}

func (f *fakeVM) set(name string, running bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, exists := f.boxes[name]; !exists {
		return fmt.Errorf("no box named %s", name)
	}
	f.boxes[name] = running
	return nil
}

func (f *fakeVM) Create(ctx context.Context, spec Spec, imageTag string) error {
	return f.add(spec.Name)
}

func (f *fakeVM) Copy(ctx context.Context, source string, spec Spec) error {
	return f.add(spec.Name)
}

func (f *fakeVM) Export(ctx context.Context, name, path string) error {
	return os.WriteFile(path, []byte("fake backup of "+name+"\n"), 0o600)
}

func (f *fakeVM) Import(ctx context.Context, path string, spec Spec) error {
	return f.add(spec.Name)
}

func (f *fakeVM) Start(ctx context.Context, spec Spec) error  { return f.set(spec.Name, true) }
func (f *fakeVM) Stop(ctx context.Context, name string) error { return f.set(name, false) }

func (f *fakeVM) Remove(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.boxes, name)
	return nil
}

func (f *fakeVM) Running(ctx context.Context) (map[string]bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.boxes), nil
}

// Exec answers the few questions the server asks a box (see internal/server/boxes.go).
func (f *fakeVM) Exec(ctx context.Context, name, stdin string, command ...string) (string, error) {
	script := strings.Join(command, " ")
	switch {
	case strings.Contains(script, "is-active"):
		return "active\nactive\n", nil
	case strings.HasPrefix(script, "cat /etc/ssh/ssh_host_"):
		return "ssh-ed25519 AAAAfakehostkey " + name + "\n", nil
	}
	return "", nil
}

func (f *fakeVM) DialSSH(ctx context.Context, name string) (net.Conn, error) {
	return nil, fmt.Errorf("the box %s is a pretend one (POUCH_VM=fake), which cannot be connected to", name)
}
