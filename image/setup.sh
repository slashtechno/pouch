#!/bin/bash
# Turns a plain Debian 13 machine into a pouch box.
#
# pouch copies this folder to /opt/pouch-image in a fresh machine, runs
# this script there as root, and snapshots the result. Every new box starts
# from that snapshot. Change anything in this folder and the next
# "pouch new" builds a new snapshot. Existing boxes are not changed.
set -e
export DEBIAN_FRONTEND=noninteractive
files=/opt/pouch-image/files

echo "==> System packages"
# libnss-myhostname lets the box look up its own name, which sudo complains
# about otherwise. ncurses-term and kitty-terminfo describe newer terminals
# (Ghostty, kitty, WezTerm and others) to the box. Without them, programs
# such as clear and vim refuse to run when you connect from one of them.
apt-get update -qq
apt-get install -y -qq --no-install-recommends \
  systemd systemd-sysv dbus dbus-user-session libpam-systemd \
  openssh-server sudo ca-certificates curl wget gnupg \
  git gh build-essential pkg-config python3 python3-venv \
  jq ripgrep fd-find tmux vim-tiny nano less htop tree \
  unzip zip xz-utils rsync file man-db \
  iproute2 iputils-ping bind9-dnsutils libnss-myhostname \
  procps psmisc locales bash-completion \
  ncurses-term kitty-terminfo \
  > /dev/null

# Debian lets everyone use ping through a kernel setting that a container
# may not change.
setcap cap_net_raw+ep /usr/bin/ping

# Debian files Ghostty's description under "ghostty", but Ghostty itself
# says it is "xterm-ghostty".
ln -s ../g/ghostty /usr/share/terminfo/x/xterm-ghostty

echo "==> Docker"
mkdir -p /etc/apt/keyrings
curl -fsSL --retry 3 https://download.docker.com/linux/debian/gpg -o /etc/apt/keyrings/docker.asc
cp $files/docker.sources /etc/apt/sources.list.d/docker.sources
apt-get update -qq
apt-get install -y -qq --no-install-recommends \
  docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin \
  > /dev/null

echo "==> The dev user"
useradd --create-home --shell /bin/bash --uid 1000 dev
usermod --append --groups sudo,docker dev
echo "dev ALL=(ALL) NOPASSWD:ALL" > /etc/sudoers.d/dev
chmod 440 /etc/sudoers.d/dev

echo "==> SSH"
mkdir -p /etc/pouch
cp $files/sshd.conf /etc/ssh/sshd_config.d/pouch.conf
cp $files/profile.sh /etc/profile.d/pouch.sh
# Every box must have its own host key, so the image ships with none.
# The pouch-host-key service makes one when a box first starts.
rm -f /etc/ssh/ssh_host_*
cp $files/pouch-host-key.service /etc/systemd/system/pouch-host-key.service

echo "==> GPG"
# "pouch ssh -A" lets gpg in the box use the keys on your own computer. For
# that, dev's /run/user/1000 folder has to exist before anyone logs in
# ("lingering"), with a gnupg folder inside it. The linger file is what
# "loginctl enable-linger dev" makes; that command needs systemd, which is
# not running while the image is built.
mkdir -p /var/lib/systemd/linger /etc/xdg/user-tmpfiles.d
touch /var/lib/systemd/linger/dev
cp $files/gnupg-folder.conf /etc/xdg/user-tmpfiles.d/pouch.conf

echo "==> Developer tools (mise, node, bun, uv, pitchfork, starship, zoxide, tldr)"
cp $files/AGENTS.md /etc/pouch/AGENTS.md
sudo --login --user dev bash /opt/pouch-image/dev-tools.sh

echo "==> The box command and background processes"
cp $files/box /usr/local/bin/box
# Files carried inside the pouch program arrive without their "may be run"
# mark, so every script gets it here.
chmod +x /usr/local/bin/box
cp $files/pitchfork.service /etc/systemd/system/pitchfork.service

echo "==> Coding agents that install themselves when first run"
cp $files/install-on-first-use /usr/local/bin/install-on-first-use
chmod +x /usr/local/bin/install-on-first-use
ln -s install-on-first-use /usr/local/bin/claude
ln -s install-on-first-use /usr/local/bin/codex
ln -s install-on-first-use /usr/local/bin/opencode
ln -s install-on-first-use /usr/local/bin/gemini
ln -s install-on-first-use /usr/local/bin/amp
ln -s install-on-first-use /usr/local/bin/pi

echo "==> Services to start on boot"
systemctl enable ssh docker containerd pouch-host-key pitchfork
systemctl set-default multi-user.target
# A box has no hardware to manage and no console to log in on. Left alone,
# these keep systemd waiting and the box never reports "running".
systemctl mask \
  systemd-udevd.service systemd-udev-trigger.service systemd-modules-load.service \
  getty.target getty@.service serial-getty@.service

echo "==> Welcome message"
cp $files/motd /etc/motd

echo "==> Cleaning up"
# Debian's container image carries this file to stop packages from starting
# their services while an image is built. A box is a whole machine, where
# "apt-get install" should start them.
rm -f /usr/sbin/policy-rc.d
# A box is told its name when it starts. With this file it would go by the
# name that the image, or the box it was copied from, had.
rm -f /etc/hostname
# Every box must have its own machine ID, so the image ships with an empty
# one, which systemd fills in when a box first starts.
: > /etc/machine-id
apt-get clean
rm -rf /var/lib/apt/lists/* /tmp/* /root/.cache /home/dev/.cache /opt/pouch-image
echo "==> Done"
