package vm

// The only file that runs microsandbox. To replace microsandbox with
// another tool, write another implementation of VM beside this one.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// msbVM drives microsandbox through its command-line tool, msb. Each call
// is something you can paste into a terminal to see what happened (set
// MSB_HOME to the same folder first).
type msbVM struct {
	bin  string // path to msb
	home string // MSB_HOME: where microsandbox keeps boxes and snapshots
}

const (
	builderName = "pouch-builder" // temporary machine used to build the image
	baseImage   = "debian:13"
	// ImageDiskGB is the size of the image's disk. A box's disk can be
	// larger but not smaller.
	ImageDiskGB = 8
)

// ErrNotInstalled is returned when microsandbox is missing.
var ErrNotInstalled = errors.New("microsandbox, the tool that runs boxes, is not installed; install it with: curl -fsSL https://install.microsandbox.dev | sh")

// ErrNoKVM is returned on a Linux machine that cannot run virtual machines.
var ErrNoKVM = errors.New("this machine has no /dev/kvm, so it cannot run virtual machines, which is what boxes are; turn on virtualization in its BIOS or, on a rented server, ask for nested virtualization")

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
	return m.runWith(ctx, "", nil, args...)
}

// runWith is run for the few calls that need more: stdin is typed into
// the command when it is not empty, and the command's output goes to
// showTo as it appears, instead of being returned, when that is not nil.
func (m *msbVM) runWith(ctx context.Context, stdin string, showTo io.Writer, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, m.bin, args...)
	cmd.Env = append(os.Environ(), "MSB_HOME="+m.home)
	// Ctrl-C in a terminal goes to every program in the same group. In a
	// group of its own, msb keeps going until pouch decides, by way of ctx,
	// that it should stop.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	// Output and error messages are kept apart, so that a warning never
	// ends up in the middle of output that is about to be read as JSON.
	output := limitedBuffer{limit: 1 << 20}
	complaints := limitedBuffer{limit: 1 << 20}
	if showTo != nil {
		cmd.Stdout = showTo
		cmd.Stderr = showTo
	} else {
		cmd.Stdout = &output
		cmd.Stderr = &complaints
	}
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(complaints.String())
		if detail == "" {
			detail = err.Error()
		}
		return output.String(), fmt.Errorf("the VM tool failed (msb %s): %s", args[0], detail)
	}
	return output.String(), nil
}

// limitedBuffer collects output up to a limit and quietly drops the rest.
// Commands run inside a box are the box owner's to tamper with, and must
// not be able to fill the server's memory.
//
// The bytes.Buffer is a named field on purpose. Embedding it would also
// give this type the buffer's other ways of being written to, which know
// nothing of the limit, and Go uses one of them when copying a command's
// output.
type limitedBuffer struct {
	buffer bytes.Buffer
	limit  int
}

func (b *limitedBuffer) Write(data []byte) (int, error) {
	if room := b.limit - b.buffer.Len(); room > 0 {
		b.buffer.Write(data[:min(room, len(data))])
	}
	return len(data), nil
}

func (b *limitedBuffer) String() string { return b.buffer.String() }

func imageGroup(tag string) string { return "pouch-base-" + tag }

func (m *msbVM) snapshotGroups(ctx context.Context) (map[string]int, error) {
	out, err := m.run(ctx, "snapshot", "list", "--format", "json")
	if err != nil {
		return nil, err
	}
	var groups []struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}
	if err := json.Unmarshal([]byte(out), &groups); err != nil {
		return nil, fmt.Errorf("reading msb snapshot list: %w", err)
	}
	counts := map[string]int{}
	for _, g := range groups {
		counts[g.Name] = g.Count
	}
	return counts, nil
}

func (m *msbVM) HasImage(ctx context.Context, tag string) (bool, error) {
	groups, err := m.snapshotGroups(ctx)
	return groups[imageGroup(tag)] > 0, err
}

func (m *msbVM) BuildImage(ctx context.Context, tag string, archive []byte, log io.Writer) error {
	// A flat disk (rather than layers) is what lets Docker work inside.
	// 1 GB is enough for the setup script, and a build that takes more
	// can push a small server, such as a Raspberry Pi, into swapping.
	_, err := m.run(ctx, "create", baseImage, "--name", builderName, "--replace",
		"--memory", "1G", "--root-disk", fmt.Sprintf("flat:%dG", ImageDiskGB), "--quiet")
	if err != nil {
		return err
	}
	// Remove the builder whatever happens. WithoutCancel: the cleanup must
	// still run when the build was cancelled (Ctrl-C), which would
	// otherwise stop this msb call too.
	defer m.run(context.WithoutCancel(ctx), "remove", "--force", builderName)

	unpack := "mkdir -p /opt/pouch-image && tar -x -C /opt/pouch-image"
	if _, err := m.runWith(ctx, string(archive), nil, "exec", builderName, "--", "sh", "-c", unpack); err != nil {
		return err
	}
	if _, err := m.runWith(ctx, "", log, "exec", builderName, "--", "bash", "/opt/pouch-image/setup.sh"); err != nil {
		return errors.New("the box setup script (image/setup.sh) failed")
	}
	if _, err := m.run(ctx, "stop", builderName); err != nil {
		return err
	}
	m.removeGroup(ctx, imageGroup(tag)) // left behind if an earlier attempt crashed
	_, err = m.run(ctx, "snapshot", "create", imageGroup(tag), "--sandbox", builderName, "--name", "base", "--quiet")
	if err != nil {
		return err
	}
	// Boxes are full copies of the image, so images from older versions of
	// the setup script are no longer needed by anything.
	if groups, err := m.snapshotGroups(ctx); err == nil {
		for name := range groups {
			if strings.HasPrefix(name, "pouch-base-") && name != imageGroup(tag) {
				m.run(ctx, "snapshot", "remove", "--all", "--quiet", name)
			}
		}
	}
	return nil
}

// createFrom makes a box out of a snapshot group. checkpoint names the
// snapshot inside the group; it is empty for an imported group, which
// has only one.
func (m *msbVM) createFrom(ctx context.Context, group, checkpoint string, spec Spec) error {
	port, err := freePort()
	if err != nil {
		return err
	}
	args := []string{"create", "--from-snapshot", group,
		"--name", spec.Name,
		"--hostname", spec.Name,
		// Hand over to the box's own systemd, which starts sshd, Docker and
		// whatever the owner has enabled.
		"--init", "auto",
		"--cpus", fmt.Sprint(spec.CPUs),
		"--memory", fmt.Sprintf("%dG", spec.MemoryGB),
		"--root-disk", fmt.Sprintf("%dG", spec.DiskGB),
		"--port", sshPortMapping(port),
		"--quiet"}
	if checkpoint != "" {
		args = append(args, "--checkpoint", checkpoint)
	}
	_, err = m.run(ctx, args...)
	return err
}

func (m *msbVM) Create(ctx context.Context, spec Spec, imageTag string) error {
	return m.createFrom(ctx, imageGroup(imageTag), "base", spec)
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
		return fmt.Errorf("this backup could not be read; the file may be damaged: %w", err)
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

func (m *msbVM) SSHPort(ctx context.Context, name string) (int, error) {
	box, err := m.inspect(ctx, name)
	if err != nil {
		return 0, err
	}
	if box.sshPort() == 0 {
		return 0, fmt.Errorf("the box %s has no port for SSH, so it cannot be connected to; back it up and restore it to get one", name)
	}
	return box.sshPort(), nil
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
	return m.runWith(ctx, stdin, nil, append([]string{"exec", name, "--"}, command...)...)
}
