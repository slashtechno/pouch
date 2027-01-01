# Running a server

Boxes on your own computer need none of this. A server is for boxes that stay up
when your computer is off, web addresses for the apps in them, and sharing one
machine with a few other people.

## Setting up

You need a Linux machine with Docker, and a hostname, say `pouch.example.dev`,
with DNS pointing both it and `*.pouch.example.dev` at the machine. Ports 80 and
443 have to be reachable from the internet, for the HTTPS certificates.

Any Linux 5.19 or newer will do (`uname -r`), rented servers included.

On that machine:

```sh
git clone https://github.com/slashtechno/pouch
cd pouch/deploy
echo POUCH_URL=https://pouch.example.dev > .env
docker compose up -d
docker compose logs pouch
```

This runs pouch, and [Caddy](https://caddyserver.com) for HTTPS. The log has a
link in it. Open it and choose a password. You are now the user `admin`.

Then, on your own computer:

```sh
pouch login pouch.example.dev
```

Every pouch command now works on the server's boxes. `pouch use` switches between
them and the boxes on your computer, and `--on local` does it for one command.
`pouch logout pouch.example.dev` signs this computer out.

Boxes are containers. Install the server's Linux updates, and restart it when they
bring a new kernel, because that is what keeps code in a box from getting out. Names
that exist only on your network do not work in boxes, which look names up with
Google's DNS.

### Virtual machines

Boxes can be virtual machines instead, on a server with `/dev/kvm`. Many rented
servers lack it. [How they compare](using-pouch.md#containers-or-virtual-machines)
is the same as on your own computer. Add a line to `.env` before starting the
server:

```sh
echo COMPOSE_FILE=compose.yaml:compose.vm.yaml >> .env
docker compose up -d --build
```

To switch later, save what you need, delete the boxes with `pouch rm`, add or remove
the line in `.env`, and run `docker compose up -d --build`. This deletes what the
old kind leaves behind:

```sh
docker volume rm pouch_boxes pouch_podman    # after containers
docker compose exec pouch rm -r /data/vm     # after virtual machines
```

### Behind a proxy you already run

With Coolify, Traefik or a Cloudflare Tunnel, leave pouch's own Caddy out. Add this
line to `.env`, and send every pouch hostname to `localhost:8080`:

```sh
COMPOSE_FILE=compose.yaml:compose.proxy.yaml
```

If you already have a `COMPOSE_FILE` line, add `:compose.proxy.yaml` to the end
of it. If Caddy is already running, remove it with `docker compose rm -sf caddy`. A
proxy that itself runs in Docker cannot reach `localhost`; put it in the network
`pouch_default` and use `pouch:8080`.

The proxy has to pass WebSockets through and keep the `Host` header.

Cloudflare's free certificate covers `*.example.dev` but not
`*.pouch.example.dev`. With `POUCH_APP_DOMAIN=example.dev` in `.env`, apps are at
`shop.example.dev` instead. Point `*.example.dev` at pouch, or add a hostname for
each app as you expose it.

### More than one address

A server can have several addresses, such as one on your private network and one on
the internet. List them in `.env`, the main one first:

```sh
POUCH_URL=https://pouch.home.example.dev,https://pouch.example.dev
```

`pouch login` and the web page work at each. Apps go under the main one, here
`shop.pouch.home.example.dev`, unless you set `POUCH_APP_DOMAIN`. Invite links and
signing in to private apps use the main one too. An identity provider needs the
`/oidc/callback` address of each, and people have to be able to reach the provider.

## Apps

```sh
pouch expose shop 3000              # https://shop.pouch.example.dev, only for you
pouch expose shop 3000 --public     # anyone can open it
pouch expose shop 8080 --as api     # a second app, at shop-api.pouch.example.dev
pouch apps
pouch unexpose shop
```

Without `--public`, only you and the server's admins get in, after signing in.
Running `expose` again replaces the app, so repeat `--public` if you only mean to
change the port.

A private app finds out who is visiting from the `X-Pouch-User` request header. It
refuses requests sent by pages on other sites, so make it public if other sites
need to call it.

For a domain of your own, point it at the server in DNS. Then an admin can run
`pouch expose blog 8000 --public --domain blog.example.com`.

## Other people

Run these on your own computer, signed in as an admin:

```sh
pouch user add alice        # prints a link to send her
pouch user ls
pouch user rm alice
```

Alice gets her own boxes and apps, up to five boxes unless you set
`POUCH_MAX_BOXES`. With `--admin` she has no limit, can manage users, and can do
anything with anyone's boxes, including opening their private apps.

`pouch user rm` refuses while she still has boxes. Save any worth keeping with
`pouch backup` and delete them with `pouch rm` first.

`pouch user reset alice` is for a forgotten password, a lost laptop, or someone
who should no longer get in. It signs her out everywhere, disconnects her from her
boxes, and prints a link for choosing a new password; to keep her out, do not send
it. If you are locked out yourself, run `docker compose exec pouch pouch server
invite` on the server.

On the server's page, everyone can change their password and sign out computers
they used `pouch login` on.

## Signing in through your own identity provider

Pouch can use an OpenID Connect provider, such as Pocket ID, Authentik or
Keycloak, instead of passwords. Create a client there with the redirect address
`https://pouch.example.dev/oidc/callback`, add these to `.env`, and run `docker
compose up -d` again:

```
POUCH_OIDC_ISSUER=https://id.example.dev
POUCH_OIDC_CLIENT_ID=...
POUCH_OIDC_CLIENT_SECRET=...
POUCH_ADMIN=your-username-there
```

Copy the issuer exactly as the provider shows it, including any slash at the end,
and put a value containing `$` or `#` in single quotes.

You still decide who gets in: `pouch user add alice` lets the provider's `alice`
use this server, with the boxes of any `alice` who was already there. People are
matched by username alone, so it must be one they cannot change themselves, and it
has to fit pouch's rule for names: `jane.doe`, `Jane` or an email address will not
work.

Removing someone at the provider stops only new sign-ins; run `pouch user rm` or
`pouch user reset` as well.

## Settings, upgrades and backups

Settings are lines in `deploy/.env`, and `docker compose up -d` applies a change.
`docker compose exec pouch pouch server run --help` lists them. The ones you are
most likely to want are `POUCH_BOX_CPUS`, `POUCH_BOX_MEMORY_GB` and
`POUCH_BOX_DISK_GB`. They are the most one box may use, not set aside for it, so
leave room for several busy boxes at once. The disk setting applies only to new
boxes. `POUCH_BOX_IMAGE` has new boxes start as
[an image of your own](using-pouch.md#an-image-of-your-own).

To upgrade, run `git pull` and `docker compose up -d --build`. Every box restarts.
Apps and commands kept with `box keep` come back by themselves; anything else that
was running is gone. Everyone who uses the server should then upgrade the pouch on
their own computer too.

`pouch backup` saves one box. To save the whole server, copy the
`pouch_pouch-data` volume while it is stopped, and keep the copy as safe as the
server itself:

```sh
docker compose stop
docker run --rm -v pouch_pouch-data:/data -v "$PWD":/out debian:13-slim \
  tar -C /data -cSf /out/pouch-data.tar .
docker compose start
```

Copy `pouch_boxes` the same way: it has the boxes' disks. (Those of virtual
machines are in `pouch_pouch-data`, with the database and the server's key to every
box.)

Without Docker, install microsandbox (`curl -fsSL https://install.microsandbox.dev |
sh`) and run `pouch server run` with the same settings in its environment, plus
`POUCH_ADDR` for the address to listen on. Boxes are then virtual machines, and
HTTPS is up to you.
