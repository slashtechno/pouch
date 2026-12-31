package server

// Changing POUCH_VM on a pouch that has been used before.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/slashtechno/pouch/internal/vm"
)

// openVM gets the tool in POUCH_VM ready. The tools cannot open each
// other's boxes, so if boxes were made with another one, it refuses. Only
// the tool that made a box can delete it, so that has to happen before the
// setting changes. With no boxes left, it deletes what else the old tool
// kept.
func (s *Server) openVM() (vm.VM, error) {
	old, err := s.store.VMTool()
	if err != nil {
		return nil, err
	}
	if old == s.cfg.VM {
		return vm.New(s.cfg.VM, s.cfg.DataDir)
	}

	// Another command may be building an image with the old tool right now,
	// and make a box from it next.
	soon, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	unlock, err := s.lock(soon, builderLock)
	if errors.Is(err, context.DeadlineExceeded) {
		return nil, fmt.Errorf("another pouch command is still working with POUCH_VM=%s; switch when it is done", old)
	}
	if err != nil {
		return nil, err
	}
	defer unlock()

	boxes, err := s.store.ListBoxes(0) // 0: everyone's
	if err != nil {
		return nil, err
	}
	if len(boxes) > 0 {
		var names []string
		for _, b := range boxes {
			names = append(names, b.Name+" (of "+b.Owner+")")
		}
		return nil, fmt.Errorf("POUCH_VM is now %q, which cannot open the boxes made with %s: %s. "+
			"To use them, set POUCH_VM back to %s. To switch, do that first, copy out the files you want, "+
			"delete these boxes with pouch rm, and then change it again. "+
			"If %s no longer works on this machine, start afresh by moving the folder %s away",
			s.cfg.VM, old, strings.Join(names, ", "), old, old, s.cfg.DataDir)
	}
	// The new tool comes first: if it does not work, nothing is lost.
	machines, err := vm.New(s.cfg.VM, s.cfg.DataDir)
	if err != nil {
		return nil, err
	}
	var cannotRun vm.CannotRun
	if err := vm.CleanUp(old, s.cfg.DataDir); errors.As(err, &cannotRun) {
		// The old tool is gone from this machine, so nothing more can be
		// done about what it kept.
		log.Printf("anything that POUCH_VM=%s left behind is still there: %v", old, err)
	} else if err != nil {
		return nil, fmt.Errorf("could not delete what POUCH_VM=%s left behind, so nothing was switched: %w", old, err)
	}
	return machines, s.store.SetVMTool(s.cfg.VM)
}
