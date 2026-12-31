# Security

## Who is trusted

Code in a box is not trusted. A box is a virtual machine with its own
kernel, and cannot read your computer's files or another box's. It can
reach the internet, but not your computer, other machines on your network
or other boxes. A server's public address is part of the internet, though:
what listens there, boxes can reach like anyone else, even past a firewall
your provider puts in front.

The server is trusted. It holds a key to every box, tells your computer
which host key to expect from a box, and can read anything that passes
through an app's web address. Run your own, or use one run by someone you
trust. Admins are trusted with every box on their server: they can connect
to any of them and open any private app.

## How the server protects you from boxes

Every request for an app passes a check in the server of who may see that
app. Knowing or guessing a hostname gets nobody into a private one, and a
private app also refuses requests that come from pages on other
addresses.

Signing in gives your browser a separate cookie for each hostname. The
server removes its cookies from a request before passing it to a box, so an
app never sees them, and only the server sets the `X-Pouch-User` header an
app receives. On HTTPS the cookies are named `__Host-…`, which stops an app
on a neighbouring address from planting one. The server's own pages cannot
be shown inside a frame, so an app cannot hide the "sign this computer in"
button under something else.

With the default settings, apps live under the server's own hostname
(`shop.pouch.example.dev` under `pouch.example.dev`), and the measures
above are built for that. A `POUCH_APP_DOMAIN` on a different domain
altogether adds a further layer, because browsers then treat apps and the
server as unrelated sites. A parent domain (`example.dev`) does the
opposite: apps become neighbours of everything else you run there.

## How signing in works

Passwords, sign-ins and invite links are stored only as hashes, so a copy of
the database alone lets nobody in. (The whole data folder is another matter:
it holds the server's key to every box.)

`pouch login` shows a short code, which you approve in a browser where you
are signed in. Approve a code only if you just ran `pouch login` yourself.
That computer stays signed in until you run `pouch logout` there or press
"Sign out" beside it on the server's page. Either also closes the
connections it has open into boxes.

No SSH port is open to the internet. A connection into a box travels inside
an ordinary HTTPS connection to the server, which checks who you are and
whether you may reach that box.

## Backups, copies and your own keys

The settings `pouch new` copies into a box are files: a key written into
one, or into a file one links to, goes with them. So do your git name and
email.

A backup file contains everything in the box, including saved sign-ins. A
copied or restored box gets a new SSH host key. That reset runs inside the
box, so restore backups only from people you trust. A server unpacks an
uploaded backup itself, outside any box, which is one of the ways it trusts
its members.

`pouch ssh -A` lets the box use your SSH and GPG keys while you are
connected. The keys never leave your computer, but anything running in the
box can ask for them to be used during that time: to sign, to log in
elsewhere as you, and with GPG to decrypt. Use it with boxes whose
contents you trust, or with an agent that asks you before each use.

## Post-quantum

Boxes accept only post-quantum key exchange for SSH, so a recorded session
cannot be decrypted later by a quantum computer. Your `ssh` has to be OpenSSH
9.0 or newer.

Keys that sign (host keys and login keys) are still Ed25519, because
OpenSSH has no post-quantum key type yet. AGENTS.md says where to change
that when it does.
