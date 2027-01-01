package server

import (
	"context"
	"fmt"
	"log"
	"net/http"

	"github.com/slashtechno/pouch/internal/api"
	"github.com/slashtechno/pouch/internal/store"
)

// DefaultBoxImage is what every new box starts as, unless POUCH_BOX_IMAGE names
// another: Debian with the image folder's setup script run in it. GitHub builds
// it. Raise the number when you change something in that folder: an image that
// is already here is not downloaded again.
const DefaultBoxImage = "ghcr.io/slashtechno/pouch-box:1"

func (s *Server) handleImage(w http.ResponseWriter, r *http.Request, u store.User) {
	ready, err := s.vm.HasImage(r.Context(), s.cfg.BoxImage)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, api.Image{Ready: ready})
}

// downloadImage gets the box image unless it is already here.
func (s *Server) downloadImage(ctx context.Context) error {
	// Two people asking at once, or two commands on a computer without a
	// server, take turns. The second then finds the image there. No box can
	// have this lock's name, because box names have no dots.
	unlock, err := s.lock(ctx, "image.download")
	if err != nil {
		return err
	}
	defer unlock()
	ready, err := s.vm.HasImage(ctx, s.cfg.BoxImage)
	if err != nil || ready {
		return err
	}
	log.Printf("downloading the box image %s", s.cfg.BoxImage)
	if err := s.vm.DownloadImage(ctx, s.cfg.BoxImage); err != nil {
		return fmt.Errorf("the image that boxes start from, %s, could not be downloaded: %w", s.cfg.BoxImage, err)
	}
	log.Printf("the box image is ready")
	return nil
}
