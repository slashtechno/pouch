# Security

## Who is trusted

Code in a box is not trusted. It cannot read your computer's files or another
box's, and being root in a box gives it no rights outside. How well it is kept in
depends on the kind of box.

A box is a container unless you choose
[virtual machines](using-pouch.md#containers-or-virtual-machines). A hole in the
Linux it runs on could let code out of a container. Containers can also reach the
machine they are on, its network and each other. So another box can open an app that
listens on more than `localhost`, even a private one, without signing in and with a
made-up `X-Pouch-User`. On a rented server, boxes may be able to read what the
provider tells the server at 169.254.169.254, such as a set-up script.

A virtual machine can reach the internet, but not the machine it is on, that
machine's network, or other boxes.

Boxes start as an image that GitHub builds from pouch's `image` folder, or one you
choose. Whoever can publish that image decides what is in new boxes.

The server is trusted. It holds a key to every box and can read what passes
through an app's web address. Run your own, or use one run by someone you trust.
Its admins can connect to every box and open every private app.

## Apps

The server checks every request for an app, so knowing a hostname gets nobody into
a private one. Private apps also refuse requests that come from pages on other
addresses.

Your browser gets a separate cookie for each hostname, and the server removes its
cookies from a request before passing it to a box. The server's own pages cannot
be shown inside a frame, so an app cannot hide the "sign this computer in" button
under something else.

Apps normally live under the server's own hostname, and this is built for that. A
`POUCH_APP_DOMAIN` on an unrelated domain is safer still. A parent domain
(`example.dev` for `pouch.example.dev`) is less safe, because apps become
neighbours of everything else you run there.

## Signing in

Passwords, sign-ins and invite links are stored only as hashes, so a copy of the
database alone lets nobody in. The rest of the data folder has the server's key to
every box.

Approve the code that `pouch login` shows only if you just ran it yourself. That
computer stays signed in until you run `pouch logout` there or press "Sign out"
beside it on the server's page. Either also closes its connections into boxes.

No SSH port is open to the internet. Connections into boxes travel inside HTTPS to
the server, which checks who you are first.

## Backups and your own keys

The settings `pouch new` copies into a box are files, so a key written into one
goes with them. So do your git name and email.

A backup has everything in the box in it, including saved sign-ins. Restore only
backups from people you trust: what they left in the box runs there, and can see
what you put in it. The server unpacks backups itself, outside any box, so its
members are trusted that far. A copied or restored box gets a new SSH host key.

`pouch ssh -A` lets anything in the box use your SSH and GPG keys while you are
connected: to sign, to log in elsewhere as you, and with GPG to decrypt. The keys
themselves never leave your computer.

## Post-quantum

Boxes accept only post-quantum key exchange for SSH, so a session recorded today
cannot be decrypted later by a quantum computer. That takes OpenSSH 9.9 or newer
on your side. Host and login keys are still Ed25519, because OpenSSH has no
post-quantum kind yet.
