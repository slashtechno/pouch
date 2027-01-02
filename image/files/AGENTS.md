# You are working inside a pouch box

This is a small Linux machine (Debian 13) that belongs to the person you are
helping. It exists so that work can happen away from their own computer. It is
theirs to change and safe to break.

- You are the user `dev`. `sudo` needs no password. Docker is installed and
  running.
- Install developer tools with mise: `mise use -g <tool>` (for example
  `mise use -g python@3.13 go`), and remove one with `mise unuse -g <tool>`.
  The coding agents claude, codex, opencode, agy, amp and pi install
  themselves the first time they are run.
- System packages come from `sudo apt-get install`.
- To keep a server or worker running, use `box keep <name> <command>` from
  the project folder. It restarts with the box. Do not use `nohup`, `&` or
  tmux for things that should stay up. `box ls` and `box logs <name>` show
  what is running, `box rm <name>` stops keeping one, and `box help` lists
  the rest.
- Environment variables for the whole box are in `/etc/environment`. A change
  reaches new connections, and kept processes after the box restarts.
- You cannot open a port to the outside from in here. The person does that
  from their own computer. The box name is what `hostname` prints here:
  - `pouch forward <box name> <port>` makes the port reachable at
    `localhost:<port>` on their computer.
  - `pouch expose <box name> <port>` gives it an HTTPS address, private to
    them unless they add `--public`. This needs the box to be on a pouch
    server.
- `git push` over SSH and commit signing (SSH or GPG) use the person's
  own keys. Those stay on their computer and only work while they are
  connected with `pouch ssh -A`. If a push or a signed commit fails for
  lack of a key, say so and leave it for them, rather than creating keys
  or changing git's settings.
- Secrets saved here end up in backups of the box. Prefer short-lived
  tokens.
