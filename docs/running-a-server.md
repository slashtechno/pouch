# Running a server

Boxes on your own computer need none of this. A server is for boxes that
stay up when your computer is off, web addresses for the apps in them, and
sharing one machine with a few other people.

## Setting up

You need a Linux machine with `/dev/kvm` and Docker, and a hostname, say
`pouch.example.dev`, with DNS pointing both it and `*.pouch.example.dev`
at the machine. Ports 80 and 443 have to be reachable from the internet,
for the HTTPS certificates.

Boxes are virtual machines, and `/dev/kvm` is what lets a computer run
them; `ls /dev/kvm` tells you whether it is there. Most PCs have it, and
so does a Raspberry Pi 5. Many rented servers (VPSs) do not, and neither
does a Raspberry Pi Zero 2 W. On those, boxes can be containers instead,
which is set up [differently](#without-virtual-machines).

On that machine:

```sh
git clone https://github.com/slashtechno/pouch
cd pouch/deploy
echo POUCH_URL=https://pouch.example.dev > .env
docker compose up -d
docker compose logs pouch
```

This runs pouch, and [Caddy](https://caddyserver.com) for HTTPS. The first
start prints a link in the log. Open it and choose a password. You are now
the user `admin`.

Then, on your own computer:

```sh
pouch login pouch.example.dev
```

It shows a short code and opens the server's page in your browser, where
you approve the code. From then on every pouch command works on the
server's boxes. The boxes on your computer are left alone, and you can
switch back and forth:

```sh
pouch use local                 # the boxes on this computer
pouch use pouch.example.dev     # the server again
pouch ls --on local             # or just for one command
```

The choice is remembered across terminals. You can sign in to more than
one server and switch between them the same way; setting `POUCH_ON` in a
shell does what `--on` does for every command there. `pouch logout
pouch.example.dev` signs this computer out of that server.

### Behind a proxy you already run

With Coolify, Traefik or a Cloudflare Tunnel, leave pouch's own Caddy out
and send every pouch hostname to pouch's port 8080. If Caddy is already
running, remove it first with `docker compose rm -sf caddy`. Then put this
in `deploy/compose.override.yaml`, which Docker reads along with
`compose.yaml`:

```yaml
services:
  pouch:
    ports: ["127.0.0.1:8080:8080"] # or join your proxy's Docker network
  caddy:
    profiles: [unused] # never started
```

The proxy has to pass WebSockets through and keep the `Host` header.

Cloudflare's free certificate covers `*.example.dev` but not
`*.pouch.example.dev`. Adding `POUCH_APP_DOMAIN=example.dev` to `.env` puts
apps at `shop.example.dev` instead. Then either point `*.example.dev` at
pouch, which lets a box take any name there that nothing else uses, or add
a hostname for each app as you expose it. Pouch needs no setting per app:
it goes by the hostname of each request.

## Apps

```sh
pouch expose shop 3000              # https://shop.pouch.example.dev, only for you
pouch expose shop 3000 --public     # anyone can open it
pouch expose shop 8080 --as api     # a second app, at shop-api.pouch.example.dev
pouch apps
pouch unexpose shop
```

An app is private unless you add `--public`: opening it takes you through
the server's sign-in, and only you (and the server's admins) get in.
Running `expose` again replaces the app, so repeat `--public` if you only
mean to change the port.

A private app is told who is visiting in the `X-Pouch-User` request
header. It refuses requests sent by pages on other sites, so make it public
if other sites need to call it.

For a domain of your own, point it at the server in DNS and run `pouch
expose blog 8000 --public --domain blog.example.com`. Only admins can do this.

## Other people

```sh
pouch user add alice        # prints a link to send her
pouch user ls
pouch user rm alice
```

Alice gets her own boxes and apps. She can have five boxes, or whatever
`POUCH_MAX_BOXES` says; admins have no limit. `--admin` makes someone an
admin, who can also manage users and do anything with anyone's boxes,
including connecting to them and opening their private apps.

Removing a user never deletes anything by itself: `pouch user rm` refuses
while she still has boxes. Save any worth keeping with `pouch backup`,
delete them with `pouch rm`, then remove her.

Everyone can change their password on the server's page. The page also
lists the computers they have signed in with `pouch login`; "Sign out"
beside one takes away its access and its SSH key.

`pouch user reset alice` is for a forgotten password, a lost laptop, or
someone who should no longer get in. It signs her out of every browser and
computer at once, closes the connections she has open into boxes, and her
old password stops working. It prints a link where she chooses a new one;
to keep her out, do not send it. Her boxes and apps stay as they are. If
you are locked out yourself, run `docker compose exec pouch pouch server
invite` on the server.

## Signing in through your own identity provider

If you run an OpenID Connect provider such as Pocket ID, Authentik or
Keycloak, pouch can use it instead of passwords. Create a client there
with the redirect address `https://pouch.example.dev/oidc/callback`, add
these to `.env`, and run `docker compose up -d` again:

```
POUCH_OIDC_ISSUER=https://id.example.dev
POUCH_OIDC_CLIENT_ID=...
POUCH_OIDC_CLIENT_SECRET=...
POUCH_ADMIN=your-username-there
```

The issuer is the address that has `/.well-known/openid-configuration`
under it. Copy it exactly, including a slash at the end if the provider
shows one, and put a value containing `$` or `#` in single quotes.

The sign-in page then has one button, and passwords and invite links are
switched off. You still decide who gets in: `pouch user add alice` lets the
provider's `alice` use this server.

People are matched by their username at the provider and nothing else, so
it must be one they cannot change themselves (check this in Authentik and
Keycloak), and it has to fit pouch's rule for names exactly: `jane.doe`,
`Jane` or an email address will not work. Removing someone at the provider
stops new sign-ins, but the computers and browsers they already signed in keep
working until you run `pouch user reset` or `pouch user rm`.

On a server that already has users, they carry over by name: the provider's
`alice` becomes pouch's `alice`, boxes and all. So give yourself the same
username at the provider as you have in pouch (`POUCH_ADMIN=admin` if you
never changed it), and check `pouch user ls` for names that should not
carry over.

## Settings, upgrades and backups

Settings are lines in `deploy/.env`; `docker compose up -d` applies a
change. `docker compose exec pouch pouch server run --help` lists them;
the container fixes `POUCH_ADDR` and `POUCH_DATA` itself.
The ones you are most likely to want are `POUCH_BOX_CPUS`,
`POUCH_BOX_MEMORY_GB` and `POUCH_BOX_DISK_GB`, each per box. CPUs and
memory apply to every box the next time it starts, which `docker compose
up -d` sees to. Disk applies to boxes made afterwards.

Memory and disk are ceilings, but count on a busy box reaching its memory
ceiling: Linux in the box keeps files it has read in memory, and the
server may not get that memory back until the box stops. So choose a
ceiling that, times the boxes running at once, leaves room for everything
else on the machine. On one with 4 GB that also does other work,
`POUCH_BOX_MEMORY_GB=1` is a good start; fractions such as `0.5` work too.

To upgrade, `git pull` and `docker compose up -d --build`. For every box
this is a restart: apps and commands kept with `box keep` come back by
themselves within a minute or so, and anything else that was running in a
terminal there is gone. If the upgrade changed what goes into a box, the
next `pouch new` takes a few minutes, as the first one did.

With Docker, everything worth keeping is in the `pouch_pouch-data` volume:
the database, the server's key to every box, and the boxes' disks. Keep a
copy as safe as the server itself. To make one, stop the server, copy the
volume and start it again:

```sh
docker compose stop
docker run --rm -v pouch_pouch-data:/data -v "$PWD":/out debian:13-slim \
  tar -C /data -cSf /out/pouch-data.tar .
docker compose start
```

`pouch backup` saves a single box without stopping the server.

On a Raspberry Pi, `pouch cp` takes minutes rather than seconds, because
its usual filesystem (ext4) copies the whole disk.

To run a server on an Apple Silicon Mac, use `pouch server run` with the
same settings in its environment, plus `POUCH_ADDR` for the address to
listen on.

## Without virtual machines

With `POUCH_VM=incus`, boxes are containers made by
[Incus](https://linuxcontainers.org/incus/). They work the same and need
less memory, but a container is a weaker wall than a virtual machine:
[Security](security.md#boxes-that-are-containers) says what that means. If
your machine has `/dev/kvm`, stay with virtual machines.

Pouch then runs directly on the machine instead of in Docker. These steps
are for Debian 13, or a Raspberry Pi OS based on it, on a machine without
Docker: Docker's firewall rules cut Incus containers off from the internet.
(Docker inside boxes is fine.) DNS and ports are as [above](#setting-up).

First install Incus, and set aside disk space for all boxes together, here
30 GB. `df -h /` shows what is free; leave at least 5 GB of it, and more if
you will back up large boxes.

```sh
sudo apt update
sudo apt install incus-base btrfs-progs caddy
sudo incus admin init --auto --storage-backend btrfs --storage-create-loop 30
```

Build pouch on your own computer, which is quicker than on a small server,
and copy it over with two files from the `deploy` folder. If `uname -m` on
the server says `aarch64`, write `arm64` instead of `amd64`:

```sh
git clone https://github.com/slashtechno/pouch
cd pouch
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o pouch ./cmd/pouch
scp pouch deploy/pouch.service deploy/Caddyfile you@your-server:
```

On the server, run `sudo nano /etc/pouch.env` and put the settings in:

```
POUCH_URL=https://pouch.example.dev
POUCH_VM=incus
POUCH_ADDR=127.0.0.1:8080
POUCH_DATA=/var/lib/pouch
```

Then put everything in its place and start it:

```sh
sudo chmod 600 /etc/pouch.env
sudo install pouch /usr/local/bin/
sudo cp pouch.service /etc/systemd/system/
sed 's/pouch:8080/127.0.0.1:8080/' Caddyfile | sudo tee /etc/caddy/Caddyfile
sudo systemctl enable --now pouch
sudo systemctl restart caddy
sudo journalctl -u pouch --no-pager
```

The last one shows the link for choosing your password. From there it goes
on as with Docker, from `pouch login` above. Where this page has a `docker
compose` command, use these:

| To | Run |
|---|---|
| apply settings | `sudo systemctl restart pouch` |
| see the log | `sudo journalctl -u pouch --no-pager` |
| upgrade | build and `scp` again, `sudo install pouch /usr/local/bin/`, restart |
| get back in when locked out | `sudo sh -c 'set -a; . /etc/pouch.env; pouch server invite'` |
| back up | `pouch backup` for each box; accounts are in `/var/lib/pouch` |

**With little memory**, set `POUCH_BOX_MEMORY_GB` (see
[above](#settings-upgrades-and-backups)). The first `pouch new` needs about
1 GB, so on a machine with less, add swap first:

```sh
sudo fallocate -l 2G /swapfile
sudo chmod 600 /swapfile
sudo mkswap /swapfile
echo '/swapfile none swap defaults 0 0' | sudo tee -a /etc/fstab
sudo swapon -a
```

Raspberry Pi OS also ignores memory limits until you add
`cgroup_enable=memory` to the end of the line in
`/boot/firmware/cmdline.txt` and restart.

**On your own Linux computer**, for boxes without a server, install Incus as
above, run `sudo usermod -aG incus-admin $USER`, and log out and in. Then
put `export POUCH_VM=incus` in your shell's startup file. That group can do
anything on the computer, as Docker's can.

### Switching between the two

A box, and a backup of one, only works with the `POUCH_VM` it was made
with. So copy the files you want to keep to your computer, delete every box
with `pouch rm`, and then change `POUCH_VM`. If you forget a box, pouch
refuses to start and tells you which. Everything else the old setting left
behind, it deletes.

A server in Docker only does virtual machines. To move it to containers,
delete its boxes, run `docker compose down -v`, which also deletes its
accounts, remove Docker, and set up as above.

To remove pouch from Incus altogether, delete the boxes and then run:

```sh
sudo incus project delete pouch --force
sudo incus network delete pouch
sudo incus network acl delete pouch
```
