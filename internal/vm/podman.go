package vm

// Boxes as containers, which is what they are on a server unless it is told
// otherwise.
//
// /boxes/<name> holds two things: "disk", a file with the box's whole disk in
// it, and "root", the folder where that disk is mounted while it is in use.
// The file grows as the box writes, up to POUCH_BOX_DISK_GB. Podman runs what
// is in root as a container, a new one at each start.
//
// Root in a box has no rights outside it: --userns=auto makes it a user that
// owns nothing on the server, and a different one for each box. That is what
// makes it safe to give a box all it needs to run systemd and Docker.
//
// Every program here runs in a container with full rights on the machine. On a
// server that is the one pouch itself is in, set up by deploy/compose.yaml. On
// your own computer docker.go makes one. To look around in there:
//
//	docker compose exec pouch podman ps     (on a server)
//	docker exec pouch-boxes podman ps       (on your own computer)

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type podmanVM struct {
	inDocker bool // whether pouch is outside the container; see docker.go
}

// boxesDir is a volume. Besides the boxes it has names that start with a dot,
// which a box's cannot: images, and boxes still being made.
const boxesDir = "/boxes"

func boxDir(name string) string   { return filepath.Join(boxesDir, name) }
func boxRoot(name string) string  { return filepath.Join(boxesDir, name, "root") }
func boxDisk(name string) string  { return filepath.Join(boxesDir, name, "disk") }
func imageName(tag string) string { return ".image-" + tag }

// containerName is what Podman calls a box. It has a prefix because Podman,
// asked for "cafe", may answer with a container whose ID starts with cafe,
// which would be somebody else's box.
func containerName(box string) string { return "box-" + box }

func NewPodman() (VM, error) {
	if _, err := os.Stat(boxesDir); err != nil {
		return nil, errors.New("a server's boxes can be containers only when it is set up with deploy/compose.yaml; see docs/running-a-server.md")
	}
	p := &podmanVM{}
	p.removeHalfMade(context.Background())
	return p, nil
}

// removeHalfMade is for when the container has just started. Boxes that were
// being made when it stopped will not be finished.
func (p *podmanVM) removeHalfMade(ctx context.Context) {
	p.run(ctx, "find", boxesDir, "-maxdepth", "1", "-name", ".new-*", "-exec", "rm", "-r", "{}", "+")
}

func (p *podmanVM) command(ctx context.Context, program string, args ...string) *exec.Cmd {
	if p.inDocker {
		return inHelper(ctx, program, args...)
	}
	return exec.CommandContext(ctx, program, args...)
}

// run runs a program and returns what it printed.
func (p *podmanVM) run(ctx context.Context, program string, args ...string) (string, error) {
	return runCommand(p.command(ctx, program, args...), nil, nil)
}

// folders lists what is in boxesDir: boxes, images and boxes being made.
func (p *podmanVM) folders(ctx context.Context) ([]string, error) {
	names, err := p.run(ctx, "ls", "--almost-all", boxesDir)
	return strings.Fields(names), err
}

func (p *podmanVM) HasImage(ctx context.Context, tag string) (bool, error) {
	folders, err := p.folders(ctx)
	return slices.Contains(folders, imageName(tag)), err
}

func (p *podmanVM) BuildImage(ctx context.Context, tag string, archive []byte, log io.Writer) error {
	_, err := p.run(ctx, "podman", "run", "--detach", "--replace", "--pull=newer", "--name", builderName,
		"docker.io/library/"+baseImage, "sleep", "infinity")
	if err != nil {
		return err
	}
	// WithoutCancel: remove it even if the build was cancelled.
	defer p.run(context.WithoutCancel(ctx), "podman", "rm", "--force", "--time", "0", builderName)

	unpack := p.command(ctx, "podman", "exec", "--interactive", builderName,
		"sh", "-c", "mkdir -p /opt/pouch-image && tar -x -C /opt/pouch-image")
	if _, err := runCommand(unpack, bytes.NewReader(archive), nil); err != nil {
		return err
	}
	setUp := p.command(ctx, "podman", "exec", builderName, "bash", "/opt/pouch-image/setup.sh")
	if _, err := runCommand(setUp, nil, log); err != nil {
		return errors.New("the box setup script (image/setup.sh) failed")
	}
	disk, err := p.run(ctx, "podman", "mount", builderName)
	if err != nil {
		return err
	}
	half := ".new-.image"                 // no box has a dot in its name
	p.run(ctx, "rm", "-rf", boxDir(half)) // left behind if an earlier attempt was cut off
	defer p.run(context.WithoutCancel(ctx), "rm", "-rf", boxDir(half))
	if _, err := p.run(ctx, "cp", "--archive", strings.TrimSpace(disk), boxDir(half)); err != nil {
		return err
	}
	if err := p.finish(ctx, half, imageName(tag)); err != nil {
		return err
	}
	// Boxes are full copies of the image, so nothing needs the older ones.
	folders, _ := p.folders(ctx)
	for _, name := range folders {
		if strings.HasPrefix(name, imageName("")) && name != imageName(tag) {
			p.run(ctx, "rm", "-r", boxDir(name))
		}
	}
	return nil
}

// finish gives a folder its name once everything is in it, so that one that was
// cut off half-way is never taken for a box or an image.
func (p *podmanVM) finish(ctx context.Context, half, name string) error {
	// Written to the disk for real, in case the power goes next.
	if _, err := p.run(ctx, "sync", "--file-system", boxDir(half)); err != nil {
		return err
	}
	_, err := p.run(ctx, "mv", "--no-target-directory", boxDir(half), boxDir(name))
	return err
}

// makeBox makes a box with an empty disk, and runs a program that fills it. The
// program gets the folder to fill as its last argument.
func (p *podmanVM) makeBox(ctx context.Context, spec Spec, stdin io.Reader, program string, args ...string) error {
	half := ".new-" + spec.Name
	remove := func() {
		p.unmount(ctx, half)
		p.run(context.WithoutCancel(ctx), "rm", "-rf", boxDir(half))
	}
	remove() // left behind if an earlier attempt was cut off
	defer remove()
	if _, err := p.run(ctx, "mkdir", "--parents", boxRoot(half)); err != nil {
		return err
	}
	if _, err := p.run(ctx, "truncate", "--size", fmt.Sprintf("%dG", spec.DiskGB), boxDisk(half)); err != nil {
		return err
	}
	if _, err := p.run(ctx, "mkfs.ext4", "-q", "-m", "0", boxDisk(half)); err != nil {
		return err
	}
	if err := p.mount(ctx, half); err != nil {
		return err
	}
	fill := p.command(ctx, program, append(args, boxRoot(half))...)
	if _, err := runCommand(fill, stdin, nil); err != nil {
		return err
	}
	p.unmount(ctx, half)
	return p.finish(ctx, half, spec.Name)
}

func (p *podmanVM) mount(ctx context.Context, name string) error {
	p.unmount(ctx, name) // still there if the box ended by itself
	// discard: what a box deletes becomes free on the server too.
	// nodev: files that stand for a device, such as the server's disk, do not
	// work. A box cannot make one, but a backup could have one in it, and root
	// in the restored box could then read and write that disk.
	_, err := p.run(ctx, "mount", "-o", "loop,discard,nodev", boxDisk(name), boxRoot(name))
	return err
}

// unmount is for a box that is not running. It fails if nothing is mounted,
// which does not matter. --all-targets, because Podman mounts the disk a second
// time in the same place, with the owners of the files changed to suit the box.
func (p *podmanVM) unmount(ctx context.Context, name string) {
	p.run(context.WithoutCancel(ctx), "umount", "--all-targets", boxRoot(name))
}

func (p *podmanVM) Create(ctx context.Context, spec Spec, imageTag string) error {
	if err := p.makeBox(ctx, spec, nil, "cp", "--archive", boxDir(imageName(imageTag))+"/."); err != nil {
		return err
	}
	return p.Start(ctx, spec)
}

func (p *podmanVM) Copy(ctx context.Context, source string, spec Spec) error {
	if err := p.mount(ctx, source); err != nil {
		return err
	}
	defer p.unmount(ctx, source)
	if err := p.makeBox(ctx, spec, nil, "cp", "--archive", boxRoot(source)+"/."); err != nil {
		return err
	}
	return p.Start(ctx, spec)
}

// tarOptions keep everything about a file that Docker in a box relies on. The
// box is stopped meanwhile, so gzip is told that quick matters more than small.
var tarOptions = []string{"--numeric-owner", "--xattrs", "--xattrs-include=*", "--use-compress-program=gzip -1"}

func (p *podmanVM) Export(ctx context.Context, name, path string) error {
	if err := p.mount(ctx, name); err != nil {
		return err
	}
	defer p.unmount(ctx, name)
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	// Without --sparse, a file that is mostly empty space, which may claim to be
	// far bigger than the box's disk, would be written out in full.
	tar := p.command(ctx, "tar", append(tarOptions, "--create", "--sparse", "--directory", boxRoot(name), ".")...)
	tar.Stdout = file
	_, err = runCommand(tar, nil, nil)
	return err
}

func (p *podmanVM) Import(ctx context.Context, path string, spec Spec) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	if err := p.makeBox(ctx, spec, file, "tar", append(tarOptions, "--extract", "--directory")...); err != nil {
		return fmt.Errorf("this backup could not be read; it may be damaged, or hold a box that was a virtual machine, which cannot run here: %w", err)
	}
	return p.Start(ctx, spec)
}

// Start leaves DNS to Podman, which gives boxes Google's servers: the one that
// Docker gives pouch's container cannot be reached from inside a box.
func (p *podmanVM) Start(ctx context.Context, spec Spec) error {
	if err := p.mount(ctx, spec.Name); err != nil {
		return err
	}
	_, err := p.run(ctx, "podman", "run", "--detach", "--rm", "--replace",
		"--name", containerName(spec.Name),
		"--hostname", spec.Name,
		"--stop-timeout=30", // Podman's own 10 are few for a box with Docker to stop
		"--cpus", fmt.Sprint(spec.CPUs),
		"--memory", fmt.Sprintf("%dg", spec.MemoryGB),

		// See the top of this file. The lines after the first are safe only
		// because of it: they lift limits that systemd and Docker run into.
		"--userns=auto:size=65536",
		"--cap-add=all",
		"--security-opt=apparmor=unconfined",
		"--security-opt=unmask=ALL",

		// idmap: what belongs to root on the server's disk belongs, in the
		// box, to the box's root.
		"--rootfs", boxRoot(spec.Name)+":idmap", "/sbin/init")
	return err
}

func (p *podmanVM) DialSSH(ctx context.Context, name string) (net.Conn, error) {
	address, err := p.run(ctx, "podman", "inspect", "--format", "{{.NetworkSettings.IPAddress}}", containerName(name))
	if err != nil {
		return nil, err
	}
	address = strings.TrimSpace(address)
	if p.inDocker {
		return dialInHelper(address, "22"), nil
	}
	return net.DialTimeout("tcp", address+":22", dialTimeout)
}

func (p *podmanVM) Stop(ctx context.Context, name string) error {
	// WithoutCancel: a box that is half-way through stopping still writes to its
	// disk but no longer counts as running, so a backup would not wait for it.
	_, err := p.run(context.WithoutCancel(ctx), "podman", "stop", containerName(name))
	if err == nil {
		p.unmount(ctx, name)
	}
	return err
}

func (p *podmanVM) Remove(ctx context.Context, name string) error {
	// The disk is emptied first, because Podman cannot remove anything while the
	// server's own disk is full. Deleting the file would free nothing yet: it
	// stays as long as the box runs.
	p.run(ctx, "truncate", "--no-create", "--size", "0", boxDisk(name))
	if _, err := p.run(ctx, "podman", "rm", "--force", "--ignore", "--time", "0", containerName(name)); err != nil {
		return err
	}
	p.unmount(ctx, name)
	_, err := p.run(ctx, "rm", "-rf", boxDir(name))
	return err
}

func (p *podmanVM) Running(ctx context.Context) (map[string]bool, error) {
	folders, err := p.folders(ctx)
	if err != nil {
		return nil, err
	}
	names, err := p.run(ctx, "podman", "ps", "--format", "{{.Names}}")
	if err != nil {
		return nil, err
	}
	up := map[string]bool{}
	for _, name := range strings.Fields(names) {
		up[name] = true
	}
	running := map[string]bool{}
	for _, name := range folders {
		if !strings.HasPrefix(name, ".") {
			running[name] = up[containerName(name)]
		}
	}
	return running, nil
}

func (p *podmanVM) Exec(ctx context.Context, name, stdin string, command ...string) (string, error) {
	// As in msb.go: a box must not be able to hang the server.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	args := append([]string{"exec", "--interactive", containerName(name)}, command...)
	return runCommand(p.command(ctx, "podman", args...), strings.NewReader(stdin), nil)
}
