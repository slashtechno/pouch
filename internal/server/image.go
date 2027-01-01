package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"runtime"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/crane"
	registry "github.com/google/go-containerregistry/pkg/v1"

	"github.com/slashtechno/pouch/internal/api"
	"github.com/slashtechno/pouch/internal/store"
)

// DefaultBoxImage is what every new box starts as, unless POUCH_BOX_IMAGE names
// another: Debian with the image folder's setup script run in it. GitHub builds
// it whenever that folder changes.
const DefaultBoxImage = "ghcr.io/slashtechno/pouch-box:latest"

// imageLock is taken by whoever makes a box from the image, so that nobody else
// replaces the image meanwhile. No box can have this name, because box names
// have no dots.
const imageLock = "image.use"

func (s *Server) handleImage(w http.ResponseWriter, r *http.Request, u store.User) {
	ready, err := s.hasNewestImage(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, api.Image{Ready: ready})
}

// hasNewestImage reports whether the box image is here and the registry has no
// newer one. When the registry cannot be asked, as when offline, any copy will do.
func (s *Server) hasNewestImage(ctx context.Context) (bool, error) {
	asking, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	// The digest is a fingerprint of the image. It is empty if this fails.
	newest, _ := crane.Digest(s.cfg.BoxImage, crane.WithContext(asking), crane.WithAuth(authn.Anonymous),
		crane.WithPlatform(&registry.Platform{OS: "linux", Architecture: runtime.GOARCH}))
	return s.vm.HasImage(ctx, s.cfg.BoxImage, newest)
}

// updateImage downloads the box image unless the newest is here. If that fails,
// an older one will do. The caller holds imageLock.
func (s *Server) updateImage(ctx context.Context) error {
	ready, err := s.hasNewestImage(ctx)
	if err != nil || ready {
		return err
	}
	older, err := s.vm.HasImage(ctx, s.cfg.BoxImage, "")
	if err != nil {
		return err
	}
	downloading := ctx
	if older {
		// A slow network must not keep people from the image they have.
		limited, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		downloading = limited
	}
	log.Printf("downloading the box image %s", s.cfg.BoxImage)
	err = s.vm.DownloadImage(downloading, s.cfg.BoxImage)
	if err != nil && older && ctx.Err() == nil {
		log.Printf("using the box image that is already here, because the newest could not be downloaded: %v", err)
		return nil
	}
	if err != nil {
		return fmt.Errorf("the image that boxes start from, %s, could not be downloaded: %w", s.cfg.BoxImage, err)
	}
	log.Printf("the box image is ready")
	return nil
}
