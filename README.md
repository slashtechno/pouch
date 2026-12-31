# pouch

Small Linux machines of your own, called boxes. A box keeps its files, runs
Docker, and is a safe place to write code or let a coding agent loose,
away from your own computer.

![pouch new shop, pouch ssh shop, pouch cp shop shop2](demo.gif)

## Start

You need [Go](https://go.dev/dl/) to build pouch, and Docker to run boxes: on a
Mac, [OrbStack](https://orbstack.dev) or Docker Desktop. Connecting to a box takes
OpenSSH 9.9 or newer (`ssh -V`).

```sh
go install github.com/slashtechno/pouch/cmd/pouch@latest
pouch new shop
```

The first box takes a few minutes, because pouch downloads what goes into every
box. After that a new one takes seconds. If your terminal cannot find `pouch`, run
`echo 'export PATH="$HOME/go/bin:$PATH"' >> ~/.zshrc` (`~/.bashrc` on most Linux)
and open a new one.

Boxes can also be [virtual machines](docs/using-pouch.md#containers-or-virtual-machines),
which need no Docker. Neither do boxes on a [server](docs/running-a-server.md): run
`pouch login <its address>`.

## Commands

```sh
pouch new shop              # create a box
pouch ssh shop              # open a shell in it; "exit" leaves, the box keeps running
pouch ssh shop npm test     # or run one command
pouch forward shop 3000     # see the box's port 3000 at localhost:3000
pouch ls                    # list boxes
pouch stop shop             # also: start, restart
pouch cp shop shop2         # copy a box, files and all
pouch backup shop           # save it as one file
pouch restore shop-2026-01-31.pouchbox shop3
pouch rm shop               # delete it
```

`pouch --help` has the rest.

Inside a box you are the user `dev`, with `sudo`. Docker, git, gh, node,
bun, uv and python3 are there. Coding agents such as `claude` and `codex`
install themselves the first time you run them.

- [Using pouch](docs/using-pouch.md): editors, git, agents and backups
- [Running a server](docs/running-a-server.md): boxes that stay up, web addresses
  for their apps, and other people
- [Security](docs/security.md): what is protected from what
- [AGENTS.md](AGENTS.md): working on pouch itself
