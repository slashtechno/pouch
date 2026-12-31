#!/bin/bash
# Installs the developer tools. setup.sh runs this as the dev user, so
# everything lands in /home/dev and dev can change it later without sudo.
set -e

# Downloading first and running second means a failed download stops here
# with a clear error, instead of running half a script.
curl -fsSL --retry 3 https://mise.run -o /tmp/install-mise.sh
sh /tmp/install-mise.sh
rm /tmp/install-mise.sh
export PATH="$HOME/.local/bin:$HOME/.local/share/mise/shims:$PATH"
mise use -g -y node@lts bun@latest uv@latest pitchfork@latest starship@latest zoxide@latest tealdeer@latest
mise reshim

# "tldr tar" shows examples for a command. Its pages are not kept in the
# image, where they would only get old: with this setting tldr downloads
# them the first time it is used, and again once a month.
mkdir -p ~/.config/tealdeer
printf '[updates]\nauto_update = true\n' > ~/.config/tealdeer/config.toml

# A prompt with the box's name and git branch (starship), and "z" to jump
# to a folder (zoxide). They are two lines in dev's own .bashrc, so a
# person's own dotfiles replace them. The plain-text symbols need no
# special font on the computer you connect from.
mkdir -p ~/.config
starship preset plain-text-symbols -o ~/.config/starship.toml
cat >> ~/.bashrc <<'BASHRC'

# The pouch prompt and "z". Remove these two lines for plain bash.
command -v starship > /dev/null && [ "$TERM" != dumb ] && eval "$(starship init bash)"
command -v zoxide > /dev/null && eval "$(zoxide init bash)"
BASHRC

# Coding agents read a note from their own folder when they start. Every
# one of these points at the same note, which explains where the agent is
# and how this box works. "pouch copy-settings" puts a person's own
# instructions in front of the note (internal/cli/copysettings.go).
mkdir -p ~/.claude ~/.codex ~/.gemini ~/.config/opencode ~/.config/amp ~/.pi/agent
ln -s /etc/pouch/AGENTS.md ~/.claude/CLAUDE.md
ln -s /etc/pouch/AGENTS.md ~/.codex/AGENTS.md
ln -s /etc/pouch/AGENTS.md ~/.gemini/GEMINI.md # agy reads it here
ln -s /etc/pouch/AGENTS.md ~/.config/opencode/AGENTS.md
ln -s /etc/pouch/AGENTS.md ~/.config/amp/AGENTS.md
ln -s /etc/pouch/AGENTS.md ~/.pi/agent/AGENTS.md
