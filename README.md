# pouch

Small Linux machines of your own, called boxes. A box keeps its files, runs
Docker, and is a safe place to write code or let a coding agent loose,
away from your own computer.

![pouch new shop, pouch ssh shop, pouch cp shop shop2](demo.gif)

## Start

You need an Apple Silicon Mac, or Linux with `/dev/kvm`
([or without](docs/running-a-server.md#without-virtual-machines)), and
[Go](https://go.dev/dl/) to build pouch:

```sh
curl -fsSL https://install.microsandbox.dev | sh   # the tool that runs boxes
go install github.com/slashtechno/pouch/cmd/pouch@latest
pouch new shop
```

If your terminal says `pouch: command not found`, run
`echo 'export PATH="$HOME/go/bin:$PATH"' >> ~/.zshrc` and open a new
terminal. The first box takes a few minutes, because pouch downloads and
installs what goes into every box. After that a new box takes about a
second.

If your boxes are on a [pouch server](docs/running-a-server.md) instead,
skip the `curl` line and run `pouch login <its address>`. `pouch use`
switches between a server and your own computer.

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

[Using pouch](docs/using-pouch.md) covers editors, git and agents.
[Running a server](docs/running-a-server.md) is for boxes that stay up, web
addresses for their apps, and other people. [Security](docs/security.md)
says what is protected from what. To work on pouch itself, start with
[AGENTS.md](AGENTS.md).
