package vm

// Boxes as virtual machines, made with microsandbox (POUCH_VM=msb). The
// only file that runs its command, msb.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// msbVM drives microsandbox through its command-line tool, msb. Each call
// is something you can paste into a terminal to see what happened (set
// MSB_HOME to the same folder first).
type msbVM struct{ tool }

// msbHome is the folder where microsandbox keeps boxes and snapshots.
func msbHome(dataDir string) string { return filepath.Join(dataDir, "vm") }

// newMsb finds msb and prepares its data folder.
func newMsb(dataDir string) (VM, error) {
	if _, err := os.Stat("/dev/kvm"); runtime.GOOS == "linux" && errors.Is(err, os.ErrNotExist) {
		return nil, CannotRun{`this machine has no /dev/kvm, so it cannot run virtual machines. To make boxes containers instead, set POUCH_VM=incus; see "Without virtual machines" in docs/running-a-server.md`}
	}
	bin, err := findMsb()
	if err != nil {
		return nil, err
	}
	// microsandbox refuses a data folder that other accounts can write to.
	home := msbHome(dataDir)
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, err
	}
	return &msbVM{tool{bin: bin, env: "MSB_HOME=" + home}}, nil
}

// cleanUpMsb deletes everything microsandbox keeps for pouch, unless there
// is a machine among it that pouch did not expect.
func cleanUpMsb(dataDir string) error {
	home := msbHome(dataDir)
	if _, err := os.Stat(home); errors.Is(err, os.ErrNotExist) {
		return nil // it was never used
	}
	bin, err := findMsb()
	if err != nil {
		return fmt.Errorf("its files are in %s: %w", home, err)
	}
	m := &msbVM{tool{bin: bin, env: "MSB_HOME=" + home}}
	machines, err := m.Running(context.Background())
	if err != nil {
		return err
	}
	for name := range machines {
		if name != builderName {
			return fmt.Errorf("it holds a box named %s that pouch has no record of; look at it with: MSB_HOME=%s msb list. If you do not need it, delete that folder", name, home)
		}
	}
	return os.RemoveAll(home)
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
	return "", CannotRun{"microsandbox, the tool that runs boxes, is not installed; install it with: curl -fsSL https://install.microsandbox.dev | sh"}
}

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
	_, err := m.run(ctx, "create", "debian:13", "--name", builderName, "--replace",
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
		"--memory", fmt.Sprintf("%dM", spec.MemoryMB),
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
		return cannotRestore("virtual machines", err)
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
			"--memory", fmt.Sprintf("%dM", spec.MemoryMB)}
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
	ctx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()
	return m.runWith(ctx, stdin, nil, append([]string{"exec", name, "--"}, command...)...)
}
