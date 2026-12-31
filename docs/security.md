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

### Boxes that are containers

With `POUCH_VM=incus` a box has the same limits, but they rest on less. A
container shares the kernel of the machine it is on, so one bug in that
kernel can let code out of its box and into everything else there. A box
can also slow the others down more, and code that tries to can get past its
disk limit and fill the space set aside for all boxes. So:

- Keep the machine updated, and restart it when there is a new kernel.
- Keep nothing else of value on it.
- Give accounts only to people you would trust with the machine itself.

For running code you have reason to suspect, use virtual machines.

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

Every secret below is a long random string, and the server stores only its
SHA-256 hash. A copy of the database alone lets nobody in. (A copy of the
whole data folder is another matter: it holds the server's key to every
box.)

**In a browser.** Your password is checked against a bcrypt hash, or your
identity provider vouches for you. The server then sets a session cookie
on its own hostname, good for 30 days. After five wrong passwords in a row
for a name, that name is refused for a minute. Invite links work once, for
24 hours, and a new one cancels the old. With an identity provider set,
the password and invite pages do not exist.

**On a computer, with `pouch login`.** The CLI asks the server to start a
login and gets back a short code to show you and a long secret that it
keeps to itself. You approve the code in a browser where you are signed
in. The CLI, which has been asking with its long secret, is then given a
token, once. It saves the token in `~/.config/pouch/config.json`, readable
only by you, and sends it with every later command. The short code is
useless to anyone without the long secret. Approve a code only if you just
ran `pouch login` yourself.

A token does not expire. `pouch logout` revokes it, and so does "Sign out"
beside that computer on the server's page. Either one also closes the SSH
connections you have open into boxes.

**Into a box, with SSH.** The CLI makes an SSH key of its own and gives the
server the public half, which the server puts into your boxes. The key
belongs to that computer's token and is removed with it. No SSH port is
open to the internet: the connection travels inside an ordinary HTTPS
connection to the server, where your token decides whether you may reach
that box. The box's host key comes from the server too, which is why SSH
never asks whether you trust it.

**Into a private app.** The app's address sends your browser to the server,
which checks your session and whether you may see that app, and sends you
back with a code that works once, for a minute, for that address only. The
address swaps it for a cookie of its own. Signing out of the server ends
these too.

## Backups, copies and your own keys

The settings `pouch new` copies into a box are files: a key written into
one, or into a file one links to, goes with them. So do your git name and
email.

A backup file contains everything in the box, including saved sign-ins. A
copied or restored box gets a new SSH host key. That reset runs inside the
box, so restore backups only from people you trust.

A server unpacks an uploaded backup itself, outside any box. With Incus,
pouch first takes out everything but the box's own files, and refuses files
that would reach outside it. With virtual machines it relies on
microsandbox for that, which is one of the ways a server trusts its members.

`pouch ssh -A` lets the box use your SSH and GPG keys while you are
connected. The keys never leave your computer, but anything running in the
box can ask for them to be used during that time: to sign, to log in
elsewhere as you, and with GPG to decrypt. Use it with boxes whose
contents you trust, or with an agent that asks you before each use.

## Post-quantum

Boxes accept only post-quantum key exchange for SSH
(`mlkem768x25519-sha256`, or `sntrup761x25519-sha512` for older clients),
so a recorded session cannot be decrypted later by a quantum computer.
Your `ssh` needs OpenSSH 9.0 or newer for that.

Keys that sign (host keys and login keys) are still Ed25519, because
OpenSSH has no post-quantum key type yet. AGENTS.md says where to change
that when it does.
