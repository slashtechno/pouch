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
// The build runs in the background, not inside a request. "pouch new"
// asks for it, then asks how it is going until it is done. A request held
// open for minutes would be cut off by some proxies, and a build should
// not die because the computer that asked went to sleep.

// prepareImage starts building the image unless it is there or already
// being built, and says which. After a failed build, asking again is how
// to try again.
func (s *Server) prepareImage(ctx context.Context) (api.Image, error) {
	s.imageMu.Lock()
	defer s.imageMu.Unlock()
	if s.image.State != api.ImageMissing {
		return s.image, nil
	}
	if s.buildCtx.Err() != nil {
		return api.Image{}, refuse(http.StatusServiceUnavailable, "the server is stopping; try again once it is back")
	}
	ready, err := s.vm.HasImage(ctx, s.imageTag)
	if err != nil {
		return api.Image{}, err
	}
	if ready {
		s.image = api.Image{State: api.ImageReady}
	} else {
		s.image = api.Image{State: api.ImageBuilding}
		s.imageBuild.Go(s.buildImage)
	}
	return s.image, nil
}

func (s *Server) buildImage() {
	err := s.buildImageOnce(s.buildCtx)
	s.imageMu.Lock()
	if err == nil {
		s.image = api.Image{State: api.ImageReady}
	} else {
		s.image = api.Image{State: api.ImageMissing, Error: err.Error()}
	}
	s.imageMu.Unlock()
	if err != nil && s.buildCtx.Err() == nil {
		log.Printf("could not build the box image: %v", err)
		log.Printf("existing boxes still work; the next \"pouch new\" tries again")
	}
}

func (s *Server) buildImageOnce(ctx context.Context) error {
	// Without a server, two commands on one computer are two programs.
	// The lock makes the second wait, and then find the image there.
	unlock := s.lock(builderLock)
	defer unlock()
	ready, err := s.vm.HasImage(ctx, s.imageTag)
	if err != nil || ready {
		return err
	}
	log.Printf("building the box image; this takes a few minutes")
	started := time.Now()
	if err := s.vm.BuildImage(ctx, s.imageTag, s.imageArchive, prefixWriter{"  image | "}); err != nil {
		return err
	}
	log.Printf("box image ready after %s", time.Since(started).Round(time.Second))
	return nil
}

// stopImageBuild ends a build in progress and waits until it has tidied
// up after itself. The lock means no new build starts while it waits.
func (s *Server) stopImageBuild() {
	s.imageMu.Lock()
	s.cancelBuild()
	s.imageMu.Unlock()
	s.imageBuild.Wait()
}

// builderLock is the name buildImageOnce locks. No box can have it,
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

func (s *Server) handlePrepareImage(w http.ResponseWriter, r *http.Request, u store.User) {
	image, err := s.prepareImage(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, image)
}

func (s *Server) handleImage(w http.ResponseWriter, r *http.Request, u store.User) {
	s.imageMu.Lock()
	image := s.image
	s.imageMu.Unlock()
	writeJSON(w, http.StatusOK, image)
}
