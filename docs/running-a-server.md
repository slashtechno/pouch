# Running a server

Boxes on your own computer need none of this. A server is for boxes that
stay up when your computer is off, web addresses for the apps in them, and
sharing one machine with a few other people.

## Setting up

You need a Linux machine with `/dev/kvm` and Docker, and a hostname, say
`pouch.example.dev`, with DNS pointing both it and `*.pouch.example.dev`
at the machine. Ports 80 and 443 have to be reachable from the internet,
for the HTTPS certificates.

`/dev/kvm` is what lets a computer run virtual machines, which is what boxes
are. Most PCs have it. Many rented servers (VPSs) do not, so ask for "nested
virtualization" before you pay for one. `ls /dev/kvm` tells you.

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
pouch, so that a box named `blog` could appear at `blog.example.dev`, or add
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

Copy the issuer exactly as the provider shows it, including any slash at the
end, and put a value containing `$` or `#` in single quotes.

Passwords and invite links are then switched off. You still decide who gets
in: `pouch user add alice` lets the provider's `alice` use this server, and
she gets the boxes of any `alice` who was already there.

People are matched by username alone, so it must be one they cannot change
themselves, and it has to fit pouch's rule for names: `jane.doe`, `Jane` or an
email address will not work. Removing someone at the provider stops only new
sign-ins; run `pouch user rm` or `pouch user reset` as well.

## Settings, upgrades and backups

Settings are lines in `deploy/.env`; `docker compose up -d` applies a
change. `docker compose exec pouch pouch server run --help` lists them;
the container fixes `POUCH_ADDR` and `POUCH_DATA` itself.
The ones you are most likely to want are `POUCH_BOX_CPUS`,
`POUCH_BOX_MEMORY_GB` and `POUCH_BOX_DISK_GB`, each per box. CPUs and
memory apply to every box the next time it starts, which `docker compose
up -d` sees to. Disk applies to boxes made afterwards.

Memory and disk are ceilings. A busy box does reach its memory ceiling, and
may keep that memory until it stops, so leave room for everything else on
the machine.

To upgrade, `git pull` and `docker compose up -d --build`. For every box
this is a restart: apps and commands kept with `box keep` come back by
themselves within a minute or so, and anything else that was running in a
terminal there is gone. If the upgrade changed what goes into a box, the
next `pouch new` takes a few minutes, as the first one did. Everyone who uses
the server should then upgrade the pouch on their own computer too.

Everything worth keeping is in the `pouch_pouch-data` volume: the
database, the server's key to every box, and the boxes' disks. Keep a copy
as safe as the server itself. To make one, stop the server, copy the
volume and start it again:

```sh
docker compose stop
docker run --rm -v pouch_pouch-data:/data -v "$PWD":/out debian:13-slim \
  tar -C /data -cSf /out/pouch-data.tar .
docker compose start
```

`pouch backup` saves a single box without stopping the server.

Without Docker, as on an Apple Silicon Mac, install microsandbox as in the
[README](../README.md#start) and run `pouch server run` with the same settings
in its environment, plus `POUCH_ADDR` for the address to listen on. HTTPS is
then up to you.
