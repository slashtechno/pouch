package server

import (
	"context"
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
// A build on a server does not stop when the "pouch new" that needed it goes
// away: it carries on to the end, and the next one finds the image there.

func (s *Server) handleImage(w http.ResponseWriter, r *http.Request, u store.User) {
	ready, err := s.vm.HasImage(r.Context(), s.imageTag)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, api.Image{Ready: ready})
}

// errStopping is what people waiting for a build hear when the server stops.
var errStopping = refuse(http.StatusServiceUnavailable, "the server stopped before the box image was built")

// buildImage builds the image unless it is already there. waiting ends when
// the person who asked goes away. That takes them out of the queue, but a
// build that has started goes on until the server itself stops.
func (s *Server) buildImage(waiting context.Context) error {
	// Two people asking at once, or two commands on a computer without a
	// server, take turns. The second then finds the image there. A server
	// that stops ends the wait too.
	waiting, stopWaiting := context.WithCancel(waiting)
	defer stopWaiting()
	stopWatching := context.AfterFunc(s.buildCtx, stopWaiting)
	defer stopWatching()
	unlock, err := s.lock(waiting, builderLock)
	if err != nil {
		if s.buildCtx.Err() != nil {
			return errStopping
		}
		return err
	}
	defer unlock()
	ctx := s.buildCtx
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
		return fmt.Errorf("the box image could not be built: %w\n\nThe build's output is in the server's log. For boxes on your own computer, pouch status says where that is. Running this command again tries again.", err)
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
