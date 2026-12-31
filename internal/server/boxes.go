package server

// The life of a box: made, set up, started, stopped, copied, backed up and
// removed. The API operations in api_boxes.go and streams.go call into
// this file.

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
	"github.com/slashtechno/pouch/internal/vm"
)

func (s *Server) spec(b store.Box) vm.Spec {
	return vm.Spec{
		Name:     b.Name,
		CPUs:     s.cfg.BoxCPUs,
		MemoryMB: s.cfg.BoxMemoryMB,
		DiskGB:   s.cfg.BoxDiskGB,
	}
}

// checkNewBoxName says whether a new box may have this name.
func (s *Server) checkNewBoxName(name string) error {
	if err := checkName("box names", name); err != nil {
		return err
	}
	// Besides pouch's own machines, this keeps a box from choosing an
	// address like pouch-login.example.dev that looks like the server's.
	if strings.HasPrefix(name, "pouch") {
		return refuse(http.StatusUnprocessableEntity, "names starting with pouch are reserved")
	}
	if _, err := s.store.BoxByName(name); err == nil {
		return refuse(http.StatusConflict, "the name %s is taken; choose another", name)
	}
	// A box's name is also its web address, which the owner of a box named
	// "shop" may already be using as "shop-api".
	if _, err := s.store.AppByHostname(s.appHostname(name)); err == nil {
		return refuse(http.StatusConflict, "the name %s is taken; choose another", name)
	}
	return nil
}

// addBox records a new box, has createVM build its machine, and sets it
// up. It is the shared path for new, copied and restored boxes.
func (s *Server) addBox(ctx context.Context, owner store.User, name string, createVM func(vm.Spec) error) (store.Box, error) {
	// A lock is a file named after the box, so the name has to be a
	// proper one before it gets near lock.
	if err := s.checkNewBoxName(name); err != nil {
		return store.Box{}, err
	}
	unlock, err := s.lock(ctx, name)
	if err != nil {
		return store.Box{}, err
	}
	defer unlock()

	// A machine pouch has no record of, perhaps because its database was
	// replaced by an older copy, may hold somebody's work. Leave it alone.
	machines, err := s.vm.Running(ctx)
	if err != nil {
		return store.Box{}, err
	}
	if _, exists := machines[name]; exists {
		return store.Box{}, refuse(http.StatusConflict, "there is already a machine named %s here that pouch has no record of, and it was left alone; choose another name", name)
	}
	b, err := s.recordNewBox(owner, name)
	if err != nil {
		return store.Box{}, err
	}
	err = createVM(s.spec(b))
	if err == nil {
		err = s.setUp(ctx, b)
	}
	if err != nil {
		// Leave nothing half-made behind. The caller may have gone away,
		// so the cleanup must not depend on their request.
		if cleanupErr := s.deleteMachineAndRecord(context.WithoutCancel(ctx), b); cleanupErr != nil {
			log.Printf("could not tidy up the half-made box %s; delete it with: pouch rm %s: %v", name, name, cleanupErr)
		}
		return store.Box{}, fmt.Errorf("could not set up %s: %w", name, err)
	}
	return s.store.BoxByName(name)
}

// hostKeyFile is the public half of a box's SSH host key. The type in its
// name matches the HostKey line in image/files/sshd.conf.
const hostKeyFile = "/etc/ssh/ssh_host_ed25519_key.pub"

// setUp waits for a freshly started box, records its host key and installs
// the keys allowed to log in.
func (s *Server) setUp(ctx context.Context, b store.Box) error {
	if err := s.waitReady(ctx, b.Name); err != nil {
		return err
	}
	// A copied or restored box arrives with the original's host key, and
	// two boxes with one key could pass for each other. Every new box gets
	// a new key here, so no caller can forget to ask for one.
	_, err := s.vm.Exec(ctx, b.Name, "", "sh", "-c", "rm -f /etc/ssh/ssh_host_* && ssh-keygen -A && systemctl restart ssh")
	if err != nil {
		return err
	}
	hostKey, err := s.vm.Exec(ctx, b.Name, "", "cat", hostKeyFile)
	if err != nil {
		return err
	}
	hostKey = strings.TrimSpace(hostKey)
	if hostKey == "" {
		return errors.New("the box did not report its SSH host key")
	}
	if err := s.store.SetBoxHostKey(b.ID, hostKey); err != nil {
		return err
	}
	return s.syncKeys(ctx, b)
}

// waitReady returns once the box's SSH server is up and its identity
// exists, which on a healthy box is a second or two after it starts.
func (s *Server) waitReady(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	for {
		out, err := s.vm.Exec(ctx, name, "", "systemctl", "is-active", "ssh", "pouch-host-key")
		if strings.TrimSpace(out) == "active\nactive" {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the box %s started but its SSH server did not come up in time (last check: %q, %v)", name, strings.TrimSpace(out), err)
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// syncKeys writes the list of keys allowed to SSH into a box: its
// owner's, every admin's, and the server's own key, which the server uses
// to reach apps.
func (s *Server) syncKeys(ctx context.Context, b store.Box) error {
	s.keysMu.Lock()
	defer s.keysMu.Unlock()
	keys, err := s.store.SSHKeysForBoxesOf(b.OwnerID)
	if err != nil {
		return err
	}
	keys = append(keys, s.sshPublicKey())
	content := strings.Join(keys, "\n") + "\n"
	_, err = s.vm.Exec(ctx, b.Name, content, "sh", "-c", "cat > /etc/pouch/authorized_keys && chmod 644 /etc/pouch/authorized_keys")
	return err
}

func (s *Server) newBox(ctx context.Context, owner store.User, name string) (store.Box, error) {
	ready, err := s.vm.HasImage(ctx, s.imageTag)
	if err != nil {
		return store.Box{}, err
	}
	if !ready {
		return store.Box{}, refuse(http.StatusServiceUnavailable, "the image new boxes start from is not built yet; pouch new builds it")
	}
	return s.addBox(ctx, owner, name, func(spec vm.Spec) error {
		return s.vm.Create(ctx, spec, s.imageTag)
	})
}

// recordNewBox checks that a new box may have this name and writes it
// down. A box's name is also a web address, so this takes turns with
// changes to apps (appsMu): otherwise a new box "shop-api" and an app at
// shop-api, asked for at the same moment, could both be let through. The
// same turn-taking keeps two requests at once from both slipping under
// the limit on boxes.
func (s *Server) recordNewBox(owner store.User, name string) (store.Box, error) {
	s.appsMu.Lock()
	defer s.appsMu.Unlock()
	if err := s.checkNewBoxName(name); err != nil {
		return store.Box{}, err
	}
	if err := s.checkBoxLimit(owner); err != nil {
		return store.Box{}, err
	}
	return s.store.CreateBox(name, owner.ID)
}

// checkBoxLimit says whether someone may have one more box.
func (s *Server) checkBoxLimit(owner store.User) error {
	if owner.Role == api.Admin {
		return nil
	}
	owned, err := s.store.ListBoxes(owner.ID)
	if err != nil {
		return err
	}
	if len(owned) >= s.cfg.MaxBoxes {
		return refuse(http.StatusForbidden, "you already have %d boxes, which is the limit on this server; delete one with: pouch rm <box>", len(owned))
	}
	return nil
}

// lockBox takes a box's lock and reads the box again, because it may
// have changed while this request waited its turn: stopped, or deleted,
// or deleted and its name taken by a new box.
func (s *Server) lockBox(ctx context.Context, b store.Box) (current store.Box, unlock func(), err error) {
	unlock, err = s.lock(ctx, b.Name)
	if err != nil {
		return store.Box{}, nil, err
	}
	current, err = s.store.BoxByName(b.Name)
	if err != nil || current.ID != b.ID {
		unlock()
		return store.Box{}, nil, refuse(http.StatusNotFound, "the box %s was deleted a moment ago", b.Name)
	}
	return current, unlock, nil
}

// copyBox makes a new box with the same disk as source. The source is
// stopped for the moment the copy is taken, so the copy is consistent.
func (s *Server) copyBox(ctx context.Context, owner store.User, source store.Box, name string) (store.Box, error) {
	if name == source.Name {
		// It would wait for ever, on the lock taken just below.
		return store.Box{}, refuse(http.StatusConflict, "a copy needs a name of its own")
	}
	source, unlockSource, err := s.lockBox(ctx, source)
	if err != nil {
		return store.Box{}, err
	}
	defer unlockSource()
	return s.addBox(ctx, owner, name, func(spec vm.Spec) error {
		resume, err := s.pause(ctx, source)
		if err != nil {
			return err
		}
		defer resume()
		return s.vm.Copy(ctx, source.Name, spec)
	})
}

// backupBox writes a box's disk to an archive file.
func (s *Server) backupBox(ctx context.Context, b store.Box, path string) error {
	b, unlock, err := s.lockBox(ctx, b)
	if err != nil {
		return err
	}
	defer unlock()
	resume, err := s.pause(ctx, b)
	if err != nil {
		return err
	}
	defer resume()
	return s.vm.Export(ctx, b.Name, path)
}

func (s *Server) restoreBox(ctx context.Context, owner store.User, name, path string) (store.Box, error) {
	return s.addBox(ctx, owner, name, func(spec vm.Spec) error {
		return s.vm.Import(ctx, path, spec)
	})
}

// pause stops a running box and returns the function that starts it
// again. For a box that was not running, both do nothing.
func (s *Server) pause(ctx context.Context, b store.Box) (resume func(), err error) {
	running, err := s.vm.Running(ctx)
	if err != nil {
		return nil, err
	}
	if !running[b.Name] {
		return func() {}, nil
	}
	// Once begun, this is seen through even if the request ends, because a
	// box stopped half-way would not be started again.
	if err := s.stopBox(context.WithoutCancel(ctx), b); err != nil {
		return nil, err
	}
	return func() {
		// Start it again even if the request that paused it has ended.
		if err := s.startBox(context.WithoutCancel(ctx), b); err != nil {
			log.Printf("could not start %s again: %v", b.Name, err)
		}
	}, nil
}

func (s *Server) startBox(ctx context.Context, b store.Box) error {
	// A box started now would be killed with the server, uncleanly.
	if s.stopping.Load() {
		return refuse(http.StatusServiceUnavailable, "the server is shutting down")
	}
	if err := s.vm.Start(ctx, s.spec(b)); err != nil {
		return err
	}
	if b.HostKey == "" {
		return s.setUp(ctx, b)
	}
	if err := s.waitReady(ctx, b.Name); err != nil {
		return err
	}
	return s.syncKeys(ctx, b)
}

func (s *Server) stopBox(ctx context.Context, b store.Box) error {
	s.dropSSHClient(b.ID)
	return s.vm.Stop(ctx, b.Name)
}

func (s *Server) deleteBox(ctx context.Context, b store.Box) error {
	b, unlock, err := s.lockBox(ctx, b)
	if err != nil {
		return err
	}
	defer unlock()
	s.dropSSHClient(b.ID)
	return s.deleteMachineAndRecord(ctx, b)
}

// deleteMachineAndRecord deletes a box's machine, if there is one, and
// then the box from the database. The record goes last, so that a box
// whose machine could not be deleted is still there to try again.
func (s *Server) deleteMachineAndRecord(ctx context.Context, b store.Box) error {
	machines, err := s.vm.Running(ctx)
	if err != nil {
		return err
	}
	if _, exists := machines[b.Name]; exists {
		if err := s.vm.Remove(ctx, b.Name); err != nil {
			return err
		}
	}
	return s.store.DeleteBox(b.ID)
}

// setRunning carries out api.Start, api.Stop or api.Restart and remembers
// whether the box should be running, so a stopped box stays stopped when
// the server restarts.
func (s *Server) setRunning(ctx context.Context, b store.Box, action string) error {
	want := action != api.Stop
	restart := action == api.Restart

	b, unlock, err := s.lockBox(ctx, b)
	if err != nil {
		return err
	}
	defer unlock()
	running, err := s.vm.Running(ctx)
	if err != nil {
		return err
	}
	isRunning, exists := running[b.Name]
	if !exists && want {
		return refuse(http.StatusConflict, "the disk of the box %s is gone, so it cannot start; delete what is left with: pouch rm %s", b.Name, b.Name)
	}
	// Every SSH connection comes through here asking for a start, so the
	// usual case is that there is nothing to remember and nothing to do.
	if b.WantRunning != want {
		if err := s.store.SetBoxWantRunning(b.ID, want); err != nil {
			return err
		}
	}
	if isRunning && (!want || restart) {
		if err := s.stopBox(ctx, b); err != nil {
			return err
		}
		isRunning = false
	}
	if want && !isRunning {
		return s.startBox(ctx, b)
	}
	if want && b.HostKey == "" {
		return s.setUp(ctx, b) // pouch was cut off while setting it up
	}
	return nil
}

// stoppedOnPurpose is the answer to a visitor of an app whose box its
// owner has stopped.
func stoppedOnPurpose(b store.Box) error {
	return refuse(http.StatusConflict, "the box %s is stopped", b.Name)
}

// wake is for a visitor to an app whose box does not answer. It starts
// the box if it should be running, for example after a crash, and reports
// whether it had to. A box that was stopped on purpose stays stopped:
// only someone connecting to it over SSH starts it again (see
// dialSSHPort).
func (s *Server) wake(ctx context.Context, b store.Box) (started bool, err error) {
	b, unlock, err := s.lockBox(ctx, b)
	if err != nil {
		return false, err
	}
	defer unlock()
	if !b.WantRunning {
		return false, stoppedOnPurpose(b)
	}
	running, err := s.vm.Running(ctx)
	if err != nil {
		return false, err
	}
	if running[b.Name] {
		if b.HostKey == "" {
			return true, s.setUp(ctx, b) // as in setRunning
		}
		return false, nil
	}
	s.dropSSHClient(b.ID)
	return true, s.startBox(ctx, b)
}

// signedOut finishes taking away access that a user has just lost with
// a sign-out, a reset or their removal: it closes the SSH connections
// they have open and takes their computers' keys out of boxes. It carries
// on even if the request that caused it ends first.
func (s *Server) signedOut(ctx context.Context, u store.User) {
	s.closeTunnels(u.ID)
	s.syncUserKeys(context.WithoutCancel(ctx), u)
}

// syncUserKeys refreshes the allowed keys in every running box a user's
// keys are in, after those keys change: one added, or some removed with a
// sign-out or a reset.
func (s *Server) syncUserKeys(ctx context.Context, u store.User) {
	// An admin's keys are in everyone's boxes, so all of them change.
	boxes, err := s.store.ListBoxes(scope(u))
	if err != nil {
		log.Printf("could not update SSH keys for %s: %v", u.Name, err)
		return
	}
	running, err := s.vm.Running(ctx)
	if err != nil {
		log.Printf("could not update SSH keys for %s: %v", u.Name, err)
		return
	}
	for _, b := range boxes {
		if !running[b.Name] {
			continue // gets the current keys when it next starts
		}
		if err := s.syncKeys(ctx, b); err != nil {
			log.Printf("could not update SSH keys in %s: %v", b.Name, err)
		}
	}
}
