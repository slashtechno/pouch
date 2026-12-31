package vm

// Boxes as containers, made with Incus (POUCH_VM=incus), for machines that
// cannot run virtual machines. The only file that runs its command, incus.
//
// An Incus container is a whole Debian system with its own systemd, like a
// virtual machine, but it shares the kernel of the machine it is on. That
// kernel is then all that keeps a box in, so incusProfile and incusRules
// below close what a virtual machine never had open.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// incusVM drives Incus through its command-line tool. Each call is
// something you can paste into a terminal to see what happened (run
// "export INCUS_PROJECT=pouch" first).
type incusVM struct{ tool }

// Everything pouch makes in Incus has this name: a project, which keeps
// boxes apart from containers you made yourself, and the network the boxes
// are on, with its firewall rules.
const incusName = "pouch"

// Notes that pouch leaves on the project.
const (
	incusOwner = "user.pouch.data"  // the data folder its boxes belong to
	incusSetup = "user.pouch.setup" // the version of setUp that last ran
)

// incusRules lets boxes reach the internet but not private addresses: this
// machine, others on its network, or the ones where a cloud provider hands
// out a server's secrets (169.254.169.254, and 168.63.129.16 on Azure).
// 224.0.0.0/3 is for talking to a whole network at once. Boxes have no
// IPv6, because a home network's IPv6 addresses do not look private.
//
// Nothing may connect to a box from outside, or a machine on this network
// could open an app without passing the server's check of who may see it.
// The server is let in another way: "ssh" in incusProfile.
const incusRules = `
ingress:
- action: reject
  state: enabled
egress:
- action: reject
  state: enabled
  destination: 10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,169.254.0.0/16,100.64.0.0/10,168.63.129.16/32,224.0.0.0/3,::/0
`

// incusProfile is what every box has in common. %s is the storage pool.
const incusProfile = `
config:
  # Docker in a box needs this.
  security.nesting: "true"
  # Root in one box is nobody in particular in the next.
  security.idmap.isolated: "true"
  security.guestapi: "false"
  # Without these, one box could bring down the whole machine: by filling
  # its swap once the box is out of memory, or by starting endless programs.
  limits.memory.swap: "false"
  limits.processes: "5000"
  # pouch decides which boxes run.
  boot.autostart: "false"
devices:
  root:
    type: disk
    path: /
    pool: %s
  eth0:
    type: nic
    network: pouch
    # Boxes cannot reach each other, or pass for each other.
    security.port_isolation: "true"
    security.mac_filtering: "true"
    security.ipv4_filtering: "true"
  # The way in to the box's SSH server. Each box listens on a port of its
  # own instead of this one. 127.0.0.1 means only this machine can connect:
  # the server is the one way in.
  ssh:
    type: proxy
    listen: tcp:127.0.0.1:1
    connect: tcp:127.0.0.1:22
`

func findIncus() (*incusVM, error) {
	bin, err := exec.LookPath("incus")
	if err != nil {
		return nil, CannotRun{`Incus, which POUCH_VM=incus needs, is not installed; see "Without virtual machines" in docs/running-a-server.md`}
	}
	return &incusVM{tool{bin: bin, env: "INCUS_PROJECT=" + incusName}}, nil
}

// newIncus finds Incus and makes sure it is set up for boxes.
func newIncus(dataDir string) (VM, error) {
	i, err := findIncus()
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	notes, exists, err := i.projectNotes(ctx)
	if err != nil {
		return nil, err
	}
	if exists && notes[incusOwner] != dataDir {
		return nil, fmt.Errorf("Incus on this machine already holds the boxes of another pouch, which keeps its files in %s, and there can be only one. "+
			"If that is a pouch server, use it with: pouch login <address>. Only if you moved that folder to %s, run: incus project set %s %s=%s",
			notes[incusOwner], dataDir, incusName, incusOwner, dataDir)
	}
	if notes[incusSetup] == incusSetupVersion() {
		return i, nil
	}
	return i, i.setUp(ctx, dataDir, exists)
}

// incusSetupVersion changes whenever the rules or the profile do. After an
// upgrade that changes them, setUp runs again, and boxes that already exist
// get the new ones too.
func incusSetupVersion() string {
	sum := sha256.Sum256([]byte(incusRules + incusProfile))
	return hex.EncodeToString(sum[:6])
}

// setUp makes the project, network and settings that boxes need. It can be
// run again when only some of them exist.
func (i *incusVM) setUp(ctx context.Context, dataDir string, projectExists bool) error {
	// Boxes go where "incus admin init" was told to keep containers.
	pool, err := i.run(ctx, "profile", "device", "get", "default", "root", "pool", "--project", "default")
	if err != nil {
		return CannotRun{`Incus has no storage set up yet; run the "incus admin init" command in docs/running-a-server.md`}
	}
	if !projectExists {
		if _, err := i.run(ctx, "project", "create", incusName, "--config", incusOwner+"="+dataDir); err != nil {
			return err
		}
	}
	// "show" fails for something that does not exist yet.
	if _, err := i.run(ctx, "network", "acl", "show", incusName); err != nil {
		if _, err := i.run(ctx, "network", "acl", "create", incusName); err != nil {
			return err
		}
	}
	if _, err := i.runWith(ctx, incusRules, nil, "network", "acl", "edit", incusName); err != nil {
		return err
	}
	if _, err := i.run(ctx, "network", "show", incusName); err != nil {
		_, err := i.run(ctx, "network", "create", incusName, "ipv6.address=none", "security.acls="+incusName,
			"security.acls.default.egress.action=allow", "security.acls.default.ingress.action=allow")
		if err != nil {
			return err
		}
	}
	profile := fmt.Sprintf(incusProfile, strings.TrimSpace(pool))
	_, err = i.runWith(ctx, profile, nil, "profile", "edit", "default")
	// Incus also updates every box, and complains about those that are busy
	// or have a full disk. They get the new settings when they next start.
	if err != nil && !strings.Contains(err.Error(), "profile change still saved") {
		return err
	}
	_, err = i.run(ctx, "project", "set", incusName, incusSetup+"="+incusSetupVersion())
	return err
}

// projectNotes reads the settings of pouch's project, if there is one.
func (i *incusVM) projectNotes(ctx context.Context) (notes map[string]string, exists bool, err error) {
	out, err := i.run(ctx, "project", "list", "--format", "json")
	if err != nil {
		return nil, false, err
	}
	var projects []struct {
		Name   string            `json:"name"`
		Config map[string]string `json:"config"`
	}
	if err := json.Unmarshal([]byte(out), &projects); err != nil {
		return nil, false, fmt.Errorf("reading incus project list: %w", err)
	}
	for _, p := range projects {
		if p.Name == incusName {
			return p.Config, true, nil
		}
	}
	return nil, false, nil
}

// cleanUpIncus deletes everything setUp and BuildImage made. Incus refuses
// to delete a project that still has a box in it.
func cleanUpIncus(dataDir string) error {
	i, err := findIncus()
	if err != nil {
		return err
	}
	ctx := context.Background()
	notes, exists, err := i.projectNotes(ctx)
	if err != nil || !exists || notes[incusOwner] != dataDir {
		return err
	}
	// The base, and a builder if a build was cut off.
	if err := i.removeOwnExcept(ctx, ""); err != nil {
		return err
	}
	// The Debian that bases are built from, which Incus keeps for a while.
	downloads, err := i.run(ctx, "image", "list", "--format", "csv", "--columns", "f")
	if err != nil {
		return err
	}
	for _, download := range strings.Fields(downloads) {
		if _, err := i.run(ctx, "image", "delete", download); err != nil {
			return err
		}
	}
	for _, command := range [][]string{
		{"project", "delete", incusName},
		// Networks and their rules are never inside a project of one's own.
		{"network", "delete", incusName, "--project", "default"},
		{"network", "acl", "delete", incusName, "--project", "default"},
	} {
		if _, err := i.run(ctx, command...); err != nil {
			return err
		}
	}
	return nil
}

// What the rest of pouch calls the image is a stopped container here, the
// base, and a new box is a copy of it. Incus has images of its own too,
// which pouch uses only for backups.
const basePrefix = "pouch-base-"

// removeOwnExcept deletes every container that is pouch's own, not a box,
// except the one with this name.
func (i *incusVM) removeOwnExcept(ctx context.Context, keep string) error {
	containers, err := i.Running(ctx)
	if err != nil {
		return err
	}
	for name := range containers {
		if strings.HasPrefix(name, "pouch-") && name != keep {
			if err := i.Remove(ctx, name); err != nil {
				return err
			}
		}
	}
	return nil
}

func (i *incusVM) HasImage(ctx context.Context, tag string) (bool, error) {
	containers, err := i.Running(ctx)
	_, exists := containers[basePrefix+tag]
	return exists, err
}

func (i *incusVM) BuildImage(ctx context.Context, tag string, archive []byte, log io.Writer) error {
	// Remove the builder whatever happens: one left behind by an attempt
	// that crashed, and this one if it fails or is cancelled (Ctrl-C).
	i.Remove(ctx, builderName)
	defer i.Remove(context.WithoutCancel(ctx), builderName)
	port, err := freePort()
	if err != nil {
		return err
	}
	_, err = i.run(context.WithoutCancel(ctx), append([]string{"init", "images:debian/13", builderName, "--quiet"},
		incusSettings(Spec{CPUs: 2, MemoryMB: 1024, DiskGB: ImageDiskGB}, port)...)...)
	if err != nil {
		return err
	}
	// Debian's image has Incus write each container's name into files in it.
	// Those files are the box's to replace with links to files outside, so
	// boxes, which are copies of this container, do without.
	if _, err := i.runWith(ctx, "templates: {}\n", nil, "config", "metadata", "edit", builderName); err != nil {
		return err
	}
	if _, err := i.run(context.WithoutCancel(ctx), "start", builderName); err != nil {
		return err
	}
	// The network takes a moment to come up.
	online := "for try in $(seq 30); do getent hosts deb.debian.org > /dev/null && exit; sleep 1; done; exit 1"
	if _, err := i.run(ctx, "exec", builderName, "--", "sh", "-c", online); err != nil {
		if ctx.Err() != nil {
			return err
		}
		return errors.New("boxes have no internet connection. If Docker or a firewall runs on this machine, it is probably blocking them: https://linuxcontainers.org/incus/docs/main/howto/network_bridge_firewalld/")
	}
	unpack := "mkdir -p /opt/pouch-image && tar -x -C /opt/pouch-image"
	if _, err := i.runWith(ctx, string(archive), nil, "exec", builderName, "--", "sh", "-c", unpack); err != nil {
		return err
	}
	if _, err := i.runWith(ctx, "", log, "exec", builderName, "--", "bash", "/opt/pouch-image/setup.sh"); err != nil {
		return errors.New("the box setup script (image/setup.sh) failed")
	}
	ctx = context.WithoutCancel(ctx) // nearly there, so see it through
	if err := i.Stop(ctx, builderName); err != nil {
		return err
	}
	if _, err := i.run(ctx, "rename", builderName, basePrefix+tag); err != nil {
		return err
	}
	// Boxes are full copies, so images from older versions of the setup
	// script are no longer needed by anything.
	return i.removeOwnExcept(ctx, basePrefix+tag)
}

// incusSettings is what differs from box to box, as arguments for incus.
func incusSettings(spec Spec, sshPort int) []string {
	return []string{
		"--config", fmt.Sprintf("limits.cpu=%d", spec.CPUs),
		"--config", fmt.Sprintf("limits.memory=%dMiB", spec.MemoryMB),
		"--device", fmt.Sprintf("root,size=%dMiB", spec.DiskGB*1024),
		"--device", "ssh,listen=" + incusListen(sshPort),
	}
}

func incusListen(port int) string { return fmt.Sprintf("tcp:127.0.0.1:%d", port) }

// The incus command only passes requests on to a service, which finishes
// them even if the command is stopped half-way. So where stopping early
// would leave something behind, the functions below see it through
// (context.WithoutCancel), and the server tidies up afterwards.

// create makes a box without starting it. from is the incus command that
// makes one: "copy" with a container, or "init" with an image.
func (i *incusVM) create(ctx context.Context, spec Spec, from ...string) error {
	port, err := freePort()
	if err != nil {
		return err
	}
	args := append(from, spec.Name, "--quiet")
	_, err = i.run(context.WithoutCancel(ctx), append(args, incusSettings(spec, port)...)...)
	return err
}

func (i *incusVM) Create(ctx context.Context, spec Spec, imageTag string) error {
	if err := i.create(ctx, spec, "copy", basePrefix+imageTag); err != nil {
		return err
	}
	return i.Start(ctx, spec)
}

func (i *incusVM) Copy(ctx context.Context, source string, spec Spec) error {
	spec.DiskGB++ // a copy of a box with a full disk needs room to start
	err := i.withRoom(ctx, source, func() error { return i.create(ctx, spec, "copy", source) })
	if err != nil {
		return err
	}
	return i.Start(ctx, spec)
}

// A backup is an Incus image, which holds a box's files. An "incus export"
// would be simpler, but it also holds the box's settings, and restoring one
// that someone has changed could give their box the run of this machine.

func (i *incusVM) Export(ctx context.Context, name, path string) error {
	ctx = context.WithoutCancel(ctx)
	image := "pouch-backup-" + name
	i.removeIncusImage(ctx, image) // left behind if an earlier attempt crashed
	// -1 is the fastest compression. The default takes several times as
	// long for a file only slightly smaller.
	if _, err := i.run(ctx, "publish", name, "--alias", image, "--compression", "gzip -1", "--quiet"); err != nil {
		return err
	}
	defer i.removeIncusImage(ctx, image)
	if _, err := i.run(ctx, "image", "export", image, path, "--quiet"); err != nil {
		return err
	}
	return os.Rename(path+".tar.gz", path) // incus adds the ending
}

func (i *incusVM) Import(ctx context.Context, path string, spec Spec) error {
	spec.DiskGB++ // as in Copy
	checked := path + ".checked"
	defer os.Remove(checked)
	if err := checkBackup(ctx, path, checked, spec.Name, int64(spec.DiskGB)<<30); err != nil {
		return cannotRestore("containers", err)
	}
	ctx = context.WithoutCancel(ctx)
	image := "pouch-restore-" + spec.Name
	i.removeIncusImage(ctx, image)
	if _, err := i.run(ctx, "image", "import", checked, "--alias", image, "--quiet"); err != nil {
		return err
	}
	defer i.removeIncusImage(ctx, image)
	if err := i.create(ctx, spec, "init", image); err != nil {
		return err
	}
	return i.Start(ctx, spec)
}

func (i *incusVM) removeIncusImage(ctx context.Context, image string) {
	i.run(ctx, "image", "delete", image)
}

func (i *incusVM) Start(ctx context.Context, spec Spec) error {
	return i.withRoom(ctx, spec.Name, func() error { return i.start(ctx, spec) })
}

// withRoom does something with a box, and if the box's disk is too full for
// that, makes some room and tries again. Incus keeps a few small files of its
// own there. It is also how the owner of a full box can get in and delete
// something.
func (i *incusVM) withRoom(ctx context.Context, name string, do func() error) error {
	err := do()
	if err == nil || !strings.Contains(err.Error(), "quota exceeded") {
		return err
	}
	if growErr := i.growDisk(ctx, name, 100); growErr != nil {
		return fmt.Errorf("the disk of %s is full, and making room on it failed: %w", name, growErr)
	}
	return do()
}

// growDisk raises the most disk a box may use by some megabytes.
func (i *incusVM) growDisk(ctx context.Context, name string, megabytes int) error {
	size, err := i.run(ctx, "config", "device", "get", name, "root", "size")
	if err != nil {
		return err
	}
	// pouch writes sizes in MiB. A person changing one by hand would more
	// likely write GiB.
	var amount int
	var unit string
	fmt.Sscanf(size, "%d%s", &amount, &unit)
	switch unit {
	case "MiB":
	case "GiB":
		amount *= 1024
	default:
		return fmt.Errorf("its size is %q, which is not in MiB or GiB", strings.TrimSpace(size))
	}
	_, err = i.run(ctx, "config", "device", "set", name, "root", fmt.Sprintf("size=%dMiB", amount+megabytes))
	return err
}

func (i *incusVM) start(ctx context.Context, spec Spec) error {
	// While the box was stopped, another program may have taken the port
	// that led to it. The box would then refuse to start, so it moves to a
	// free one.
	port, err := i.SSHPort(ctx, spec.Name)
	if err != nil {
		return err
	}
	if portIsTaken(port) {
		if port, err = freePort(); err != nil {
			return err
		}
		if _, err := i.run(ctx, "config", "device", "set", spec.Name, "ssh", "listen="+incusListen(port)); err != nil {
			return err
		}
	}
	_, err = i.run(ctx, "config", "set", spec.Name,
		fmt.Sprintf("limits.cpu=%d", spec.CPUs), fmt.Sprintf("limits.memory=%dMiB", spec.MemoryMB))
	if err != nil {
		return err
	}
	_, err = i.run(context.WithoutCancel(ctx), "start", spec.Name)
	return err
}

func (i *incusVM) SSHPort(ctx context.Context, name string) (int, error) {
	listen, err := i.run(ctx, "config", "device", "get", name, "ssh", "listen")
	if err != nil {
		return 0, err
	}
	port, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(listen), "tcp:127.0.0.1:"))
	if err != nil {
		return 0, fmt.Errorf("reading the SSH port of %s: %w", name, err)
	}
	return port, nil
}

func (i *incusVM) Stop(ctx context.Context, name string) error {
	// Ask nicely first. A box whose programs will not end is switched off.
	if _, err := i.run(ctx, "stop", name, "--timeout", "20"); err == nil {
		return nil
	}
	_, err := i.run(ctx, "stop", name, "--force")
	return err
}

func (i *incusVM) Remove(ctx context.Context, name string) error {
	// Left behind if pouch was killed during a backup or a restore.
	i.removeIncusImage(ctx, "pouch-backup-"+name)
	i.removeIncusImage(ctx, "pouch-restore-"+name)
	_, err := i.run(ctx, "delete", "--force", name)
	return err
}

// Running also lists the base and, during a build, the builder. No box
// can have a name like theirs.
func (i *incusVM) Running(ctx context.Context) (map[string]bool, error) {
	out, err := i.run(ctx, "list", "--format", "csv", "--columns", "ns")
	if err != nil {
		return nil, err
	}
	running := map[string]bool{}
	for _, line := range strings.Fields(out) {
		name, status, _ := strings.Cut(line, ",")
		running[name] = status == "RUNNING"
	}
	return running, nil
}

func (i *incusVM) Exec(ctx context.Context, name, stdin string, command ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()
	return i.runWith(ctx, stdin, nil, append([]string{"exec", name, "--"}, command...)...)
}
