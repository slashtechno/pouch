package vm

// Containers on your own computer. Podman, which runs them, needs Linux and full
// rights on it. So pouch makes one container in Docker for it, called pouch-boxes,
// and runs every command of podman.go in there. The boxes are inside it, and
// nothing of pouch itself is.
//
// A server needs none of this: there, pouch is already in such a container.

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"strings"
	"syscall"

	"github.com/slashtechno/pouch"
)

const (
	// helperName is the container's name, and its two volumes begin with it.
	helperName = "pouch-boxes"
	// helperImage ends in a number. Raise it after changing the podman part of
	// the Dockerfile, or the options of "docker run" below. The next command then
	// replaces the container, which stops every box.
	helperImage = helperName + ":2"
)

// ErrNoDocker is returned when Docker is missing or not running.
var ErrNoDocker = errors.New("boxes run in Docker, which pouch cannot reach; start it, or install it: on a Mac, OrbStack or Docker Desktop. " +
	"To use virtual machines instead, which need no Docker, run: pouch config")

// NewPodmanInDocker is NewPodman for a computer where pouch runs by itself.
func NewPodmanInDocker(ctx context.Context) (VM, error) {
	// Making the container takes a while the first time, and Ctrl-C has to end it.
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	if _, err := docker(ctx, "version"); err != nil {
		return nil, fmt.Errorf("%w\n\nWhat went wrong: %v", ErrNoDocker, err)
	}
	p := &podmanVM{inDocker: true}
	// The label says that pouch made the container, and which version of it. The
	// image's name would not do: where "docker" is really Podman, it gets
	// "localhost/" in front.
	state, _ := docker(ctx, "inspect", "--format", `{{index .Config.Labels "pouch"}} {{.State.Running}}`, helperName)
	switch strings.TrimSpace(state) {
	case helperImage + " true":
		return p, nil
	case helperImage + " false":
		if _, err := docker(ctx, "start", helperName); err != nil {
			return nil, err
		}
	default:
		fmt.Fprintln(os.Stderr, "Preparing Docker for boxes. This happens once and takes a minute or so…")
		build := exec.CommandContext(ctx, "docker", "build", "--target", "podman", "--tag", helperImage, "-")
		// "docker build" is two programs, and both have to end.
		build.Cancel = func() error { return syscall.Kill(-build.Process.Pid, syscall.SIGTERM) }
		if _, err := runCommand(build, bytes.NewReader(pouch.Dockerfile), nil); err != nil {
			return nil, cmp.Or(ctx.Err(), err)
		}
		// The one of an older pouch makes way. One that is not pouch's stays, and
		// Docker then says that the name is taken.
		if strings.HasPrefix(state, helperName+":") {
			docker(ctx, "stop", helperName)
			docker(ctx, "rm", helperName)
		}
		// All but the label are explained in deploy/compose.yaml.
		_, err := docker(ctx, "run", "--detach", "--name", helperName, "--label=pouch="+helperImage, "--init",
			"--privileged", "--cgroupns=host", "--tmpfs=/run", "--volume=/dev:/dev",
			"--volume="+helperName+":"+boxesDir,
			"--volume="+helperName+"-podman:/var/lib/containers",
			"--stop-timeout=120", helperImage,
			// Does nothing until Docker stops it, and then stops the boxes, so
			// that their disks are closed cleanly.
			"sh", "-c", "trap 'podman stop --all' TERM; sleep infinity & wait")
		if err != nil {
			return nil, err
		}
	}
	p.removeHalfMade(ctx)
	return p, nil
}

func docker(ctx context.Context, args ...string) (string, error) {
	return runCommand(exec.CommandContext(ctx, "docker", args...), nil, nil)
}

// inHelper makes a command that runs in the container.
func inHelper(ctx context.Context, program string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "docker", append([]string{"exec", "--interactive", helperName, program}, args...)...)
	// Ending "docker exec" leaves the program it started running, so that one is
	// ended first, found by its whole command line.
	cmd.Cancel = func() error {
		line := regexp.QuoteMeta(strings.Join(append([]string{program}, args...), " "))
		exec.Command("docker", "exec", helperName, "pkill", "--full", "--exact", "--", line).Run()
		return cmd.Process.Kill()
	}
	return cmd
}

// dialInHelper connects to an address that exists only in the container. What is
// written to the connection is typed into a program there, which passes it on.
func dialInHelper(host, port string) net.Conn {
	near, far := net.Pipe()
	cmd := inHelper(context.Background(), "socat", "STDIO", "TCP:"+host+":"+port)
	cmd.Stdout = far
	// Not cmd.Stdin = far: Run would then wait for more to type after socat has ended.
	stdin, _ := cmd.StdinPipe()
	go func() {
		io.Copy(stdin, far)
		stdin.Close()
	}()
	go func() {
		cmd.Run()
		far.Close()
	}()
	return near
}
