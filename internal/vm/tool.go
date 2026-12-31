package vm

// What msb.go and incus.go share: running a command-line program, and
// finding free ports.

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// tool is a command-line program that makes boxes.
type tool struct {
	bin string // path to the program
	env string // a setting it needs, such as MSB_HOME=/data/vm
}

// run calls the program and returns what it printed.
func (t tool) run(ctx context.Context, args ...string) (string, error) {
	return t.runWith(ctx, "", nil, args...)
}

// runWith is run for the few calls that need more: stdin is typed into
// the command when it is not empty, and the command's output goes to
// showTo as it appears, instead of being returned, when that is not nil.
func (t tool) runWith(ctx context.Context, stdin string, showTo io.Writer, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, t.bin, args...)
	cmd.Env = append(os.Environ(), t.env)
	// Ctrl-C in a terminal goes to every program in the same group. In a
	// group of its own, this one keeps going until pouch decides, by way of
	// ctx, that it should stop.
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
		return output.String(), fmt.Errorf("the command %s %s failed: %s", filepath.Base(t.bin), args[0], detail)
	}
	return output.String(), nil
}

// execTimeout is how long a command the server runs in a box may take.
// They are all quick, and a box that has been tampered with to hang must
// not hang the server too.
const execTimeout = 30 * time.Second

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

// cannotRestore explains a backup that could not be read. boxes is what
// this pouch makes.
func cannotRestore(boxes string, err error) error {
	return fmt.Errorf("this backup could not be read. Boxes are %s here, so a backup from a pouch where they are not cannot be used; otherwise the file may be damaged: %w", boxes, err)
}
