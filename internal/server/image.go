package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/slashtechno/pouch/internal/api"
	"github.com/slashtechno/pouch/internal/store"
)

// The box image is what every new box starts as: Debian with the image
// folder's setup script run in it. Building it downloads a lot and takes
// minutes, so it happens when somebody first asks for a box, not every
// time the server starts or is upgraded.
//
// "pouch new" waits on the build the way "pouch backup" waits on a backup
// (see streams.go). Unlike a backup, a build on a server does not stop when
// the command that asked for it goes away: it carries on to the end, and
// the next "pouch new" finds the image there.

func (s *Server) handleImage(w http.ResponseWriter, r *http.Request, u store.User) {
	ready, err := s.vm.HasImage(r.Context(), s.imageTag)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, api.Image{Ready: ready})
}

func (s *Server) handleBuildImage(w http.ResponseWriter, r *http.Request, u store.User) {
	ws, done := s.openStream(w, r)
	if ws == nil {
		return
	}
	defer done()
	sendResult(ws, s.buildImage(keepAwake(r.Context(), ws)))
}

// errStopping is what people waiting for a build hear when the server stops.
var errStopping = refuse(http.StatusServiceUnavailable, "the server stopped before the box image was built")

// buildImage builds the image unless it is already there. waiting ends when
// the person who asked goes away. That takes them out of the queue, but a
// build that has started goes on until the server itself stops.
func (s *Server) buildImage(waiting context.Context) error {
	// Two people asking at once, or two commands on a computer without a
	// server, take turns. The second then finds the image there.
	unlock, err := s.tryLock(builderLock)
	for errors.Is(err, errLocked) {
		select {
		case <-waiting.Done():
			return waiting.Err()
		case <-s.buildCtx.Done():
			return errStopping
		case <-time.After(300 * time.Millisecond):
		}
		unlock, err = s.tryLock(builderLock)
	}
	if err != nil {
		return err
	}
	defer unlock()
	ctx := s.buildCtx
	if ctx.Err() != nil {
		return errStopping
	}
	ready, err := s.vm.HasImage(ctx, s.imageTag)
	if err != nil || ready {
		return err
	}
	log.Printf("building the box image; this takes a few minutes")
	started := time.Now()
	if err := s.vm.BuildImage(ctx, s.imageTag, s.imageArchive, prefixWriter{"  image | "}); err != nil {
		if ctx.Err() != nil {
			return errStopping
		}
		return err
	}
	log.Printf("box image ready after %s", time.Since(started).Round(time.Second))
	return nil
}

// builderLock is the name buildImage locks. No box can have it,
// because box names have no dots.
const builderLock = "image.build"

// prefixWriter writes each line it is given to the log with a prefix, so
// the setup script's output is easy to tell apart.
type prefixWriter struct{ prefix string }

func (p prefixWriter) Write(data []byte) (int, error) {
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		// A carriage return inside a line is a progress bar redrawing
		// itself, hundreds of times for one download.
		line = strings.TrimSuffix(line, "\r")
		if strings.TrimSpace(line) != "" && !strings.Contains(line, "\r") {
			fmt.Fprintln(log.Writer(), p.prefix+line)
		}
	}
	return len(data), nil
}
