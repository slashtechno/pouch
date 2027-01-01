package vm

// Boxes as virtual machines, for those who choose them in pouch config, or with
// deploy/compose.vm.yaml on a server. This is the only file that runs
// microsandbox.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// msbVM drives microsandbox through its command-line tool, msb. Each call
// is something you can paste into a terminal to see what happened (set
// MSB_HOME to the same folder first).
type msbVM struct {
	bin  string // path to msb
	home string // MSB_HOME: where microsandbox keeps boxes and snapshots
}

// ErrNotInstalled is returned when microsandbox is missing.
var ErrNotInstalled = errors.New("microsandbox, the tool that runs boxes, is not installed; install it with: curl -fsSL https://install.microsandbox.dev | sh")

// ErrNoKVM is returned on a Linux machine that cannot run virtual machines.
var ErrNoKVM = errors.New("this machine has no /dev/kvm, which it needs to run boxes; turn on virtualization in its BIOS or, on a rented server, ask for nested virtualization. With Docker, pouch does not need it: https://github.com/slashtechno/pouch#start")

// NewMsb finds msb and prepares its data folder.
func NewMsb(home string) (VM, error) {
	if _, err := os.Stat("/dev/kvm"); runtime.GOOS == "linux" && errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoKVM
	}
	bin, err := findMsb()
	if err != nil {
		return nil, err
	}
	// microsandbox refuses a data folder that other accounts can write to.
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, err
	}
	return &msbVM{bin: bin, home: home}, nil
}

func findMsb() (string, error) {
	if path, err := exec.LookPath("msb"); err == nil {
		return path, nil
	}
	if userHome, err := os.UserHomeDir(); err == nil {
		for _, dir := range []string{".microsandbox/bin", ".local/bin"} {
			path := filepath.Join(userHome, dir, "msb")
			if _, err := os.Stat(path); err == nil {
				return path, nil
			}
		}
	}
	return "", ErrNotInstalled
}

// run calls msb and returns what it printed.
func (m *msbVM) run(ctx context.Context, args ...string) (string, error) {
	return m.runWith(ctx, "", args...)
}

// runWith is run for a call that is given something to read.
func (m *msbVM) runWith(ctx context.Context, stdin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, m.bin, args...)
	cmd.Env = append(os.Environ(), "MSB_HOME="+m.home)
	return runCommand(cmd, strings.NewReader(stdin))
}

func (m *msbVM) HasImage(ctx context.Context, image, digest string) (bool, error) {
	// This also fails for other reasons, which DownloadImage will then report.
	about, err := m.run(ctx, "image", "inspect", image, "--format", "json")
	return err == nil && strings.Contains(about, digest), ctx.Err()
}

func (m *msbVM) DownloadImage(ctx context.Context, image string) error {
	// Without --force, msb is content with any version that is here.
	if _, err := m.run(ctx, "pull", image, "--force", "--materialize", "flat", "--quiet"); err != nil {
		return err
	}
	// Deletes the version that just lost its name to the new one.
	m.run(ctx, "image", "prune", "--dangling-only", "--yes", "--quiet")
	return nil
}

func (m *msbVM) Create(ctx context.Context, spec Spec, image string) error {
	// A flat disk (rather than layers) is what lets Docker work inside.
	return m.create(ctx, spec, image, "--pull", "never", "--root-disk", fmt.Sprintf("flat:%dG", spec.DiskGB))
}

// createFrom makes a box out of a snapshot group. checkpoint names the
// snapshot inside the group; it is empty for an imported group, which
// has only one.
func (m *msbVM) createFrom(ctx context.Context, group, checkpoint string, spec Spec) error {
	from := []string{"--from-snapshot", group, "--root-disk", fmt.Sprintf("%dG", spec.DiskGB)}
	if checkpoint != "" {
		from = append(from, "--checkpoint", checkpoint)
	}
	return m.create(ctx, spec, from...)
}

// create makes and starts a box. from says what its disk starts as.
func (m *msbVM) create(ctx context.Context, spec Spec, from ...string) error {
	port, err := freePort()
	if err != nil {
		return err
	}
	_, err = m.run(ctx, append([]string{"create",
		"--name", spec.Name,
		"--hostname", spec.Name,
		// Hand over to the box's own systemd, which starts sshd, Docker and
		// whatever the owner has enabled.
		"--init", "auto",
		"--cpus", fmt.Sprint(spec.CPUs),
		"--memory", fmt.Sprintf("%dG", spec.MemoryGB),
		"--port", sshPortMapping(port),
		"--quiet"}, from...)...)
	return err
}

// tempGroup names a snapshot that exists only for the length of one call.
func tempGroup(name string) string { return "pouch-tmp-" + name }

// removeGroup is cleanup, so it runs even if ctx was cancelled.
func (m *msbVM) removeGroup(ctx context.Context, group string) {
	m.run(context.WithoutCancel(ctx), "snapshot", "remove", "--all", "--quiet", group)
}

func (m *msbVM) Copy(ctx context.Context, source string, spec Spec) error {
	group := tempGroup(spec.Name)
	m.removeGroup(ctx, group) // left behind if an earlier attempt crashed
	if _, err := m.run(ctx, "snapshot", "create", group, "--sandbox", source, "--name", "copy", "--quiet"); err != nil {
		return err
	}
	defer m.removeGroup(ctx, group)
	return m.createFrom(ctx, group, "copy", spec)
}

func (m *msbVM) Export(ctx context.Context, name, path string) error {
	group := tempGroup(name)
	m.removeGroup(ctx, group)
	if _, err := m.run(ctx, "snapshot", "create", group, "--sandbox", name, "--name", "backup", "--quiet"); err != nil {
		return err
	}
	defer m.removeGroup(ctx, group)
	_, err := m.run(ctx, "snapshot", "export", group, "--checkpoint", "backup", "--output", path)
	return err
}

func (m *msbVM) Import(ctx context.Context, path string, spec Spec) error {
	group := tempGroup(spec.Name)
	m.removeGroup(ctx, group)
	if _, err := m.run(ctx, "snapshot", "import", group, "--file", path); err != nil {
		return fmt.Errorf("this backup could not be read; it may be damaged, or hold a box that was a container, which cannot run here: %w", err)
	}
	defer m.removeGroup(ctx, group)
	return m.createFrom(ctx, group, "", spec)
}

func (m *msbVM) Start(ctx context.Context, spec Spec) error {
	box, err := m.inspect(ctx, spec.Name)
	if err != nil {
		return err
	}
	// microsandbox refuses these changes while a box runs.
	if box.Status != "running" {
		changes := []string{"modify", spec.Name,
			"--cpus", fmt.Sprint(spec.CPUs),
			"--memory", fmt.Sprintf("%dG", spec.MemoryGB)}
		// While the box was stopped, another program may have taken the
		// port that led to it. The box would then refuse to start, so it
		// moves to a free one.
		if portIsTaken(box.sshPort()) {
			port, err := freePort()
			if err != nil {
				return err
			}
			changes = append(changes,
				"--port-rm", fmt.Sprintf("127.0.0.1:%d", box.sshPort()),
				"--port", sshPortMapping(port))
		}
		if _, err := m.run(ctx, changes...); err != nil {
			return err
		}
	}
	_, err = m.run(ctx, "start", spec.Name)
	return err
}

// DialSSH connects to a port that only this machine can connect to. createFrom
// picks a free one, and Start another if some program has taken it since.
func (m *msbVM) DialSSH(ctx context.Context, name string) (net.Conn, error) {
	box, err := m.inspect(ctx, name)
	if err != nil {
		return nil, err
	}
	if box.sshPort() == 0 {
		return nil, fmt.Errorf("the box %s has no port for SSH, so it cannot be connected to; back it up and restore it to get one", name)
	}
	return net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", box.sshPort()), dialTimeout)
}

// inspected is the part of "msb inspect" that pouch reads.
type inspected struct {
	Status string `json:"status"`
	Config struct {
		Network struct {
			Ports []struct {
				GuestPort int `json:"guest_port"`
				HostPort  int `json:"host_port"`
			} `json:"ports"`
		} `json:"network"`
	} `json:"config"`
}

func (m *msbVM) inspect(ctx context.Context, name string) (inspected, error) {
	var box inspected
	out, err := m.run(ctx, "inspect", name, "--format", "json")
	if err != nil {
		return box, err
	}
	if err := json.Unmarshal([]byte(out), &box); err != nil {
		return box, fmt.Errorf("reading msb inspect: %w", err)
	}
	box.Status = strings.ToLower(box.Status)
	return box, nil
}

// sshPort is the port on this machine that leads to port 22 in the box,
// or 0 if there is none.
func (box inspected) sshPort() int {
	for _, port := range box.Config.Network.Ports {
		if port.GuestPort == 22 {
			return port.HostPort
		}
	}
	return 0
}

// sshPortMapping is how msb is told to send a port on this machine to the
// box's SSH server. 127.0.0.1 means only this machine can connect: the
// server is the one way in.
func sshPortMapping(port int) string {
	return fmt.Sprintf("127.0.0.1:%d:22", port)
}

// freePort asks the system for a port that nothing is using.
func freePort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port, nil
}

// portIsTaken reports whether some program answers on the port. Asking
// by connecting, rather than by trying to listen there, also notices a
// program that listens on every address of this machine at once.
func portIsTaken(port int) bool {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func (m *msbVM) Stop(ctx context.Context, name string) error {
	_, err := m.run(ctx, "stop", name)
	return err
}

func (m *msbVM) Remove(ctx context.Context, name string) error {
	_, err := m.run(ctx, "remove", "--force", name)
	return err
}

func (m *msbVM) Running(ctx context.Context) (map[string]bool, error) {
	out, err := m.run(ctx, "list", "--format", "json")
	if err != nil {
		return nil, err
	}
	var boxes []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal([]byte(out), &boxes); err != nil {
		return nil, fmt.Errorf("reading msb list: %w", err)
	}
	running := map[string]bool{}
	for _, b := range boxes {
		running[b.Name] = strings.EqualFold(b.Status, "running")
	}
	return running, nil
}

func (m *msbVM) Exec(ctx context.Context, name, stdin string, command ...string) (string, error) {
	// Everything the server runs in a box is quick. A box that has been
	// tampered with to hang must not hang the server too.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return m.runWith(ctx, stdin, append([]string{"exec", name, "--"}, command...)...)
}
