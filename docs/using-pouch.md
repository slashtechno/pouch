# Using pouch

Everything here works the same whether your boxes are on your own computer
or on a [server](running-a-server.md). `pouch status` says which, and
where pouch keeps its files; `pouch use` switches between them.

## Boxes

A box is a small virtual machine running Debian. You are `dev`, and `sudo`
asks for no password. Nothing in the box can reach the files on your own
computer. Its name is 2 to 32 lowercase letters, digits and dashes,
starting with a letter.

A box is `running` or `stopped` (or `missing`, if its disk was deleted
behind pouch's back; `pouch rm` clears it away). Boxes keep running when you close the
terminal. `pouch stop shop` stops one, and so does restarting your
computer. Connecting to a stopped box starts it again.

## Getting in

```sh
pouch ssh shop
pouch ssh shop docker ps
```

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
pouch never sees it, and none of the sign-ins on your own computer are
copied in.

To skip that for every new project, set up one box the way you like it and
copy it: `pouch cp base shop`.

Each agent is shown a short note when it starts, `/etc/pouch/AGENTS.md`,
that explains the box to it.

## Seeing an app that runs in a box

```sh
pouch forward shop 3000
```

While this runs, `http://localhost:3000` on your computer is port 3000 in
the box. If 3000 is taken on your computer, `pouch forward shop 3000 8080`
uses `localhost:8080` instead.

## Tools and things that keep running

Inside a box, `box` is a short helper for two everyday jobs:

```sh
box add go python@3.13        # install a tool
box keep web npm run dev      # keep a command running, also after restarts
box ls                        # what is being kept running
box logs web
box rm web
```

A kept command runs from the folder you were in when you kept it. Under
the hood these are [mise](https://mise.jdx.dev) and
[Pitchfork](https://pitchfork.jdx.dev), and you can use both directly.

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

To sign commits, tell git in the box once which key is yours, then sign
with `git commit -S` while connected with `-A`. With GPG, the box also
needs the public half of your key:

```sh
gpg --export --armor you@example.com | pouch ssh shop gpg --import
pouch ssh shop git config --global user.signingkey you@example.com
```

With an SSH key, inside the box while connected with `-A`:

```sh
dev@shop:~$ git config --global gpg.format ssh
dev@shop:~$ git config --global user.signingkey "key::$(ssh-add -L | head -n 1)"
```

If you would rather not forward keys, `gh auth login` in the box makes git
work over HTTPS instead.

## Copies and backups

```sh
pouch cp shop shop2
pouch backup shop                              # writes shop-2026-01-31.pouchbox
pouch restore shop-2026-01-31.pouchbox shop3
```

The box stops for a moment while a copy or backup is taken. A backup holds
everything in the box, including any sign-ins saved there, so keep it as
safe as you would keep those. On a server, only admins can restore one.

## Changing, upgrading and removing pouch

What goes into a box is `image/setup.sh` and the files beside it. Change
them, run `go install ./cmd/pouch` again, and the next `pouch new` builds
boxes the new way. Upgrading pouch is the same: get the new source and
run `go install ./cmd/pouch`. Boxes you already have are left as they are.

New boxes on your own computer get 2 CPUs, up to 2 GB of memory and up to
20 GB of disk. Set `POUCH_BOX_CPUS`, `POUCH_BOX_MEMORY_GB` or
`POUCH_BOX_DISK_GB` in your shell to change that.

To remove pouch from your computer, delete your boxes with `pouch rm`,
then the folders `pouch status` lists, and the `pouch` program itself.
