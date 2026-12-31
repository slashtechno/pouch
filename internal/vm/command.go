package vm

import (
	"bytes"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// runCommand runs one of the programs that boxes need, such as msb, podman or
// tar, and returns what it printed. stdin is typed into the program when it is
// not nil. The program's output goes to showTo as it appears, instead of being
// returned, when that is not nil.
func runCommand(cmd *exec.Cmd, stdin io.Reader, showTo io.Writer) (string, error) {
	// Ctrl-C in a terminal goes to every program in the same group. In a
	// group of its own, this one keeps going until pouch decides, by way of
	// the command's context, that it should stop.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if stdin != nil {
		cmd.Stdin = stdin
	}
	// Output and error messages are kept apart, so that a warning never
	// ends up in the middle of output that is about to be read as JSON.
	output := limitedBuffer{limit: 1 << 20}
	complaints := limitedBuffer{limit: 1000} // the first few say what is wrong
	if showTo != nil {
		cmd.Stdout = showTo
		cmd.Stderr = showTo
	} else {
		if cmd.Stdout == nil { // a backup goes straight to its file
			cmd.Stdout = &output
		}
		cmd.Stderr = &complaints
	}
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(complaints.String())
		if detail == "" {
			detail = err.Error()
		}
		return output.String(), fmt.Errorf("a tool that boxes need failed (%s %s): %s", filepath.Base(cmd.Path), strings.Join(cmd.Args[1:min(len(cmd.Args), 6)], " "), detail)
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
