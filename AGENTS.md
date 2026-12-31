# Working on pouch

pouch is a self-hosted home for small, persistent Linux machines ("boxes").
Its owner is a hobbyist and a Go beginner who wants to be able to read,
maintain and re-architect all of it by hand. That decides most trade-offs.

## Pillars

1. **Readable in a year.** When two approaches both work, pick the one that
   is easier to understand later, even if it is more typing now. Plain
   functions and plain SQL over frameworks, generics and reflection.
2. **Few features that feel finished.** Polish what exists before adding.
   A command should print one clear result line or one clear error that says
   what to do next. No half-built flags, no TODO stubs.
3. **Familiar ideas.** Docker, plain HTTP, SSH, SQL, systemd. If a newcomer
   would have to learn a new concept to follow the code, that concept has to
   earn its place.
4. **Less to look after.** A well-backed library is welcome when it replaces
   code the owner would otherwise maintain. A dependency that saves twenty
   lines is not.
5. **Don't overfit.** Simple does not mean naive: keep the security rules
   below, handle errors, and follow ordinary Go practice. Equally, don't
   build for scale, plugins or configurations nobody has asked for.

## Rules that follow from them

- One binary. `pouch server run` is the server; every other command is a
  client of its HTTP API. Without a server, a command runs that same API
  inside itself (`internal/server/local.go`), so there is one code path.
  New behaviour goes in the API first, then the CLI.
- Never lean on precedent as a reason for poor code, and do not let an
  existing comment talk you out of an objectively better solution. If the
  better way means rearranging what is there, rearrange it.
- Before adding a command, flag or setting, ask what breaks without it. A
  feature nobody asked for is a cost. Copying another product's feature is
  not a reason.
- Each package has one job, and a file is named for what a newcomer would
  look for (`proxy.go`, `tunnel` code in `streams.go`, `boxes.go`). Split a
  file when it starts doing two jobs, not to hit a line count.
- All SQL lives in `internal/store/store.go`. The tools that run boxes are
  each called from one file, behind the small `vm.VM` interface:
  `internal/vm/msb.go` runs `msb`, `internal/vm/incus.go` runs `incus`, and
  nothing else may.
- Request and response shapes live in `internal/api`, shared by server and
  CLI.
- What goes into a box is the `image/` folder: `setup.sh` and the files it
  copies. Prefer editing those to adding provisioning code in Go. Keep the
  shell plain: a list of commands a beginner can read top to bottom.
- The VM tool, microsandbox, was chosen after trying it on a Mac and a
  Raspberry Pi 5: it runs inside a container given `/dev/kvm`, boots
  systemd, and its `msb` command does everything pouch needs without cgo.
  It is the default because virtual machines are the stronger wall. Incus
  is for machines that cannot run them, such as many VPSs. A third tool
  has to run somewhere these two cannot.
- Documentation is the README and three pages in `docs/`. Write it the way
  you would explain it to a friend: short, in order of what they need
  first, without a heading or a table for every thought. Add a page only
  for a new kind of reader. When behaviour changes, change the page that
  describes it in the same piece of work.
- Explain *why* in comments, where the reason is not obvious. Don't narrate
  what the code does.
- Tests cover behaviour a user would notice breaking (permissions, routing,
  login). Skip tests that only restate the implementation.
- Target current versions of Go, tools and libraries. No compatibility code
  for old ones.
- Prefer post-quantum cryptography where the tools support it. SSH keys are
  still Ed25519 because OpenSSH has no post-quantum key type yet; when it
  does (`ssh-mldsa44-ed25519` is the likely name), change `HostKey` in
  `image/files/sshd.conf` together with `hostKeyFile` in
  `internal/server/boxes.go`, `ensureSSHKey` in `internal/cli/ssh.go` and
  `loadOrCreateSSHKey` in `internal/server/boxssh.go`.
- Schema changes are new files in `internal/store/migrations/`; never edit
  an applied migration.
- Error messages reach people through the CLI, which capitalises the first
  letter. Start them with an ordinary word, not a name or hostname, and say
  what to do next when there is something to do.

## Where things are

| Folder | Job |
|---|---|
| `internal/cli` | the commands: what you type and what gets printed |
| `internal/client` | one method per API request |
| `internal/api` | the shapes of requests and replies |
| `internal/server` | start-up and shutdown (`server.go`), settings (`config.go`), changing `POUCH_VM` (`switch.go`), the API (`api*.go`, and `streams.go` for SSH and what takes long: new, copy, backup and restore), sign-in (`auth.go`, `oidc.go`), web pages (`web.go`), apps (`proxy.go`), what happens to a box (`boxes.go`), the image new boxes start from (`image.go`), connections into boxes (`boxssh.go`), running without a server (`local.go`) |
| `internal/store` | every SQL statement, and the migrations |
| `internal/vm` | the tools that run boxes: virtual machines (`msb.go`) or containers (`incus.go`, and `backup.go`, which checks backups for it) |
| `internal/paths` | where pouch keeps its files on a computer |
| `image` | what goes into a box |
| `deploy` | running a server with Docker, or with systemd (`pouch.service`) |

`pouch new shop` runs through them in order: `cli/boxes.go` calls
`client.NewBox`, which opens `/api/boxes/shop/new`; `server/api.go` routes
that to `handleNewBox`, and `newBox` in `server/boxes.go` does the work. Every
command follows the same path.

## Security rules that must survive any refactor

- Code inside a box is untrusted. Session cookies are per hostname and are
  stripped before a request is forwarded to a box.
- Every app request passes the visibility check in the server. Hiding a
  hostname is never the protection.
- Passwords, invite codes, sessions and API tokens are stored only as
  hashes. (The short code `pouch login` shows is not a secret: it is useless
  without the secret half the waiting computer holds, which is hashed.)
- A copied or restored box gets a new SSH host key.
- A box reaches the internet but not the machine it is on, that machine's
  network, or other boxes. microsandbox does this by default; for Incus it
  is in `incusRules` and `incusProfile`.
- A backup is untrusted too. It may hold files, but never settings of the
  box. For Incus, `internal/vm/backup.go` makes sure of that.

## Checking your work

```sh
go build ./... && go vet ./... && go test ./...
POUCH_VM=fake go run ./cmd/pouch server run     # no real boxes needed
```

Real boxes need microsandbox (`msb`) and either an Apple Silicon Mac or
Linux with `/dev/kvm`. `POUCH_VM=incus` needs a Debian 13 machine, which may
be a virtual one. See `docs/` for using, running and deploying.
