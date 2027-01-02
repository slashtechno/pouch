# Using pouch

This is the same whether your boxes are on your own computer or on a
[server](running-a-server.md). `pouch status` says which.

## Boxes

A box is a small machine running Debian. You are `dev` in it, and `sudo` asks for no
password. It cannot read the files on your own computer.

Boxes keep running when you close the terminal. `pouch stop shop` stops one, and
so does restarting your computer. Connecting to a stopped box starts it again.
`pouch ls` calls a box `missing` if its disk was deleted behind pouch's back;
`pouch rm` clears it away. It also says so after you switch from one Docker to
another, such as from OrbStack to Docker Desktop. Then switch back instead.

A few letters of a box's name are enough: `pouch ssh sh`. Scripts, other people's
boxes and `pouch rm` need the whole name.

The prompt shows the box's name and the git branch, and `z` jumps to a folder you
have been in before. For plain bash, delete their two lines at the end of the
box's `~/.bashrc`.

## Editors, scp and rsync

Add the line that `pouch ssh-config` prints to your `~/.ssh/config`. The box is
then the SSH host `shop.pouch`, for `scp notes.txt shop.pouch:`, for VS Code with
the Remote - SSH extension, and for any other program that uses SSH.

## Coding agents

```sh
pouch ssh shop
dev@shop:~$ claude
```

The first run installs the agent and prints a link for signing in. Open it in the
browser on your own computer and paste back the code. The sign-in is saved in the
box; pouch never sees it. To skip this for every new project, set up one box the
way you like it and copy it: `pouch cp base shop`.

A new box gets your git name and email, and the skills, commands, instructions
and settings that Claude Code, Codex and Pi keep in your home folder. It never
gets sign-ins or history. After you change something, `pouch copy-settings shop`
sends it all again and replaces what the box had, except its git name and email.
`pouch config` chooses what is copied, and `pouch new shop --no-settings` leaves
it all out.

Agents are told about the box by `/etc/pouch/AGENTS.md`.

## Seeing an app that runs in a box

```sh
pouch forward shop 3000         # the box's port 3000, at localhost:3000
pouch forward shop 3000 8080    # or at localhost:8080
```

It works for as long as the command runs.

## Tools, and things that keep running

[mise](https://mise.jdx.dev) installs tools: `mise use -g go python@3.13`, and
`mise unuse -g go` to remove one.

`box` keeps a command running, and starts it again whenever the box starts:

```sh
box keep web npm run dev      # runs in the folder you are in
box ls
box logs web --tail
box restart web
box rm web                    # stop keeping it running
```

It is a short layer over [Pitchfork](https://pitchfork.jdx.dev), which you can
also use directly.

Environment variables for everything in a box go in `/etc/environment`, one
`NAME=value` a line: `sudo nano /etc/environment`, then `pouch restart <box>`.
Every program in the box can read them, and copies and backups have them too.

## Git, as yourself

A box holds no keys of yours. Either run `gh auth login` in it, or connect with
`-A` to use the SSH and GPG keys on your computer:

```sh
pouch ssh -A shop
dev@shop:~$ git clone git@github.com:you/project.git
```

The keys never leave your computer, but until you disconnect anything in the box
can use them. Use `-A` with boxes whose contents you trust.

To sign commits, the box has to know which key is yours. With an SSH key, inside
the box while connected with `-A`:

```sh
git config --global gpg.format ssh
git config --global user.signingkey "key::$(ssh-add -L | head -n 1)"
git config --global commit.gpgsign true
```

With GPG, on your own computer, using the key ID that
`git config user.signingkey` shows there:

```sh
gpg --export 3AA5C34371567BD2 | pouch ssh shop gpg --import
pouch ssh shop git config --global user.signingkey 3AA5C34371567BD2
pouch ssh shop git config --global commit.gpgsign true
```

Commits then fail when you are not connected with `-A`, so none goes unsigned by
accident.

## Copies and backups

```sh
pouch cp shop shop2
pouch backup shop                              # writes shop-2026-01-31.pouchbox
pouch restore shop-2026-01-31.pouchbox shop3
```

The box is stopped meanwhile and then started again, so finish what is running in
it first. A backup has everything in the box in it, sign-ins included, so keep it
safe.

`pouch restore --on pouch.example.dev shop-2026-01-31.pouchbox shop` moves a box to
a server. It needs the same kind of processor (a box from an Apple Silicon Mac will
not run on Intel or AMD) and the same
[kind of box](#containers-or-virtual-machines).

## Containers or virtual machines

Boxes are containers unless you choose otherwise. You use both kinds the same way,
Docker in them included.

| | Containers | Virtual machines |
|---|---|---|
| Work on | anything with Docker and Linux 5.19 or newer | an Apple Silicon Mac, or Linux with `/dev/kvm` |
| Memory an idle box takes | under 100 MB | about 600 MB, and more after a busy time, until it stops |
| To get out of a box, code needs a hole in | the Linux it runs on | the virtual machine, which is found less often |
| Boxes can reach your network and each other | yes | no |

Containers are the lighter choice and virtual machines the safer one. On a Mac,
all containers share the memory of the one virtual machine that Docker itself runs
in, and that is also the most they can use together.

On your own computer there are three layers. Your Docker runs one container,
`pouch-boxes`; stopping it stops all boxes. Podman in there runs each box as a
container, and each box has its own Docker. Root in a box is an ordinary user outside
it, which Docker calls
[user namespace remapping](https://docs.docker.com/engine/security/userns-remap/).

For virtual machines on your own computer, install
[microsandbox](https://microsandbox.dev) with
`curl -fsSL https://install.microsandbox.dev | sh`, and choose them in
`pouch config`. A server has [its own setting](running-a-server.md#virtual-machines).
A computer has one kind at a time, so delete your boxes before you change it.
Neither a box nor a backup can change from one kind to the other.

## An image of your own

New boxes start as a copy of an image that pouch downloads. To have more in them,
make your own from it, with a `Dockerfile`:

```dockerfile
FROM ghcr.io/slashtechno/pouch-box:latest
RUN apt-get update && apt-get install -y ffmpeg
```

```sh
docker build --pull --tag ghcr.io/you/my-box --push .
```

For a server with another kind of processor than your computer, add
`--platform linux/amd64` (Intel and AMD) or `linux/arm64` (ARM).

Then name it in `pouch config`, or on a server with `POUCH_BOX_IMAGE`. Anyone must be
able to download it. To change it, or to get what is new in pouch's, run the same
command again.

`pouch new` downloads the image if there is a newer one, and makes do with the one
it has when it cannot, such as when you are offline or it takes over five minutes.
Boxes you already have stay as they are.

An image for containers does not have to be published. Leave out `--push`, and hand
it to pouch yourself:

```sh
docker save ghcr.io/you/my-box | docker exec -i pouch-boxes podman load
```

On a server, that is `docker compose exec -T pouch podman load`.

## Changing, upgrading and removing pouch

`pouch status` says what your boxes are and where pouch keeps its files.
`pouch config` sets how much CPU, memory and disk a box on your computer may use.
CPU and memory change the next time a box starts, disk only for new boxes.

To upgrade pouch, run the `go install` line from the
[README](../README.md#start) again. Your boxes stay, though an upgrade may stop them. Inside a box,
`sudo apt update && sudo apt upgrade` and `mise upgrade` update its tools.

To remove pouch, delete your boxes with `pouch rm`. Then delete what it keeps in
Docker, the folders `~/.config/pouch`, `~/.local/share/pouch` and
`~/.local/state/pouch`, the line in `~/.ssh/config`, and the `pouch` program itself:

```sh
docker rm -f pouch-boxes
docker volume rm pouch-boxes pouch-boxes-podman
docker image rm $(docker images --quiet pouch-boxes)
```
