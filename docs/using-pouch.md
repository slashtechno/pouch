# Using pouch

Everything here works the same whether your boxes are on your own computer
or on a [server](running-a-server.md). `pouch status` says which, and
where pouch keeps its files.

## Boxes

A box is a small Linux machine running Debian. You are `dev`, and `sudo`
asks for no password. Nothing in the box can reach the files on your own
computer. Its name is 2 to 32 lowercase letters, digits and dashes,
starting with a letter.

A box is `running` or `stopped` (or `missing`, if its disk was deleted
behind pouch's back; `pouch rm` clears it away). Boxes keep running when
you close the terminal. `pouch stop shop` stops one, and so does restarting your
computer. Connecting to a stopped box starts it again.

## Getting in

```sh
pouch ssh shop
pouch ssh shop docker ps
```

A few letters of a box's name are enough: `pouch ssh sh`, or `pouch ssh
psnl` for a box named personal. pouch says which box it took, and asks for
more letters when it cannot tell. This works for your own boxes, in a
terminal. Scripts, other people's boxes and `pouch rm` need the whole name.

The prompt shows the box's name and the git branch, and `z` jumps to a
folder you have been in before. For plain bash, delete their two lines at
the end of the box's `~/.bashrc`.

Other programs that use SSH, such as `scp`, `rsync` and editors, need one
line in your `~/.ssh/config`. `pouch ssh-config` prints it. After that, the
box is the SSH host `shop.pouch`:

```sh
scp notes.txt shop.pouch:
```

In VS Code, install the Remote - SSH extension and connect to the host
`shop.pouch`. Other editors that open folders over SSH work the same way.
If you use a server as well, `shop.pouch` is the `shop` in whichever place
`pouch use` last chose.

## Coding agents

```sh
pouch ssh shop
dev@shop:~$ claude
```

The first run installs the agent. It then prints a link for signing in:
open it in the browser on your own computer and paste back the code it
gives you. That sign-in is saved in the box, like any other file there.
pouch never sees it.

Each agent is shown a short note when it starts, `/etc/pouch/AGENTS.md`,
that explains the box to it.

A new box also gets your git name and email, and what Claude Code, Codex
and Pi keep in your home folder to work your way: skills, commands,
instructions, and Claude Code's and Pi's settings files. Sign-ins and
history are never copied. `pouch copy-settings shop` sends it all again
after you change something, replacing what the box had (but not a git name
or email it already has). `pouch config` chooses what is copied, and
`pouch new shop --no-settings` leaves it all out of one box.

To skip signing in for every new project, set up one box the way you like
it and copy it: `pouch cp base shop`.

## Seeing an app that runs in a box

```sh
pouch forward shop 3000
```

While this runs, `http://localhost:3000` on your computer is port 3000 in
the box. If 3000 is taken on your computer, `pouch forward shop 3000 8080`
uses `localhost:8080` instead.

## Tools and things that keep running

Tools are installed with [mise](https://mise.jdx.dev):

```sh
mise use -g go python@3.13    # install
mise unuse -g go              # remove
```

`box` keeps a command running, and starts it again whenever the box does:

```sh
box keep web npm run dev
box ls                        # what is being kept running
box logs web --tail           # its output, as it comes
box restart web
box rm web                    # stop keeping it running
```

A kept command runs from the folder you were in when you kept it. `box` is
a short layer over [Pitchfork](https://pitchfork.jdx.dev), which you can
also use directly from a project's own `pitchfork.toml`.

## Git, as yourself

A box holds no keys of yours. With `-A`, when git in the box needs a key,
the request travels back to your computer, which does the signing and
returns the result. That covers your SSH keys (ssh's own agent forwarding)
and your GPG keys. The keys never leave your computer, and it works for as
long as you stay connected:

```sh
pouch ssh -A shop
dev@shop:~$ git clone git@github.com:you/project.git
```

Anything running in the box can use your keys during that time, so use
`-A` with boxes whose contents you trust.

To sign commits, the box has to know which key is yours. With GPG,
give gpg in the box the public half of your key and tell git to sign with
it. On your own computer, with the key ID that `git config user.signingkey`
shows there:

```sh
gpg --export 3AA5C34371567BD2 | pouch ssh shop gpg --import
pouch ssh shop git config --global user.signingkey 3AA5C34371567BD2
pouch ssh shop git config --global commit.gpgsign true
```

With an SSH key, inside the box while connected with `-A`:

```sh
dev@shop:~$ git config --global gpg.format ssh
dev@shop:~$ git config --global user.signingkey "key::$(ssh-add -L | head -n 1)"
dev@shop:~$ git config --global commit.gpgsign true
```

Every commit in the box is then signed as you. The last line makes a
commit fail when you are not connected with `-A`, so that none goes
unsigned by accident.

If you would rather not forward keys, `gh auth login` in the box makes git
work over HTTPS instead.

## Copies and backups

```sh
pouch cp shop shop2
pouch backup shop                              # writes shop-2026-01-31.pouchbox
pouch restore shop-2026-01-31.pouchbox shop3
```

The box is stopped while a copy or backup is made, and then started again. A
backup holds everything in the box, including any sign-ins saved there, so
keep it as safe as you would keep those.

## Changing, upgrading and removing pouch

What goes into a box is `image/setup.sh` and the files beside it. Change
them, run `go install ./cmd/pouch` again, and the next `pouch new` builds
boxes the new way. Upgrading pouch is the same: get the new source and
run `go install ./cmd/pouch`. Boxes you already have are left as they are.

That download happens once, so a new box has the tools as they were on
that day. Inside a box, `sudo apt update && sudo apt upgrade` and
`mise upgrade` bring them up to date.

Boxes on your own computer get 2 CPUs, up to 2 GB of memory and up to
20 GB of disk. Set `POUCH_BOX_CPUS`, `POUCH_BOX_MEMORY_GB` or
`POUCH_BOX_DISK_GB` in your shell's startup file to change that. CPUs and
memory apply to a box each time it starts, disk only to new boxes.

To remove pouch from your computer, delete your boxes with `pouch rm`,
then the folders `pouch status` lists, and the `pouch` program itself. If
you use `POUCH_VM=incus`, see also
[removing pouch from Incus](running-a-server.md#switching-between-the-two).
