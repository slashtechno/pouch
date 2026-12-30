package vm

import (
	"io"
	"strings"
	"testing"
)

// Go copies a command's output with io.Copy, which looks for faster ways
// to write than Write. None of them may get past the limit.
func TestLimitedBufferKeepsItsLimit(t *testing.T) {
	b := &limitedBuffer{limit: 10}
	io.Copy(b, strings.NewReader(strings.Repeat("x", 1000)))
	if got := len(b.String()); got != 10 {
		t.Errorf("a buffer limited to 10 bytes holds %d", got)
	}
}
