#!/bin/bash
# Installs the developer tools. setup.sh runs this as the dev user, so
# everything lands in /home/dev and dev can change it later without sudo.
set -e

# Downloading first and running second means a failed download stops here
# with a clear error, instead of running half a script.
curl -fsSL https://mise.run -o /tmp/install-mise.sh
sh /tmp/install-mise.sh
rm /tmp/install-mise.sh
export PATH="$HOME/.local/bin:$PATH"
mise use -g -y node@lts bun@latest uv@latest pitchfork@latest
mise reshim

# Coding agents read a note from their own folder when they start. Every
# one of these points at the same note, which explains where the agent is
# and how this box works.
mkdir -p ~/.claude ~/.codex ~/.gemini ~/.config/opencode ~/.config/amp
ln -s /etc/pouch/AGENTS.md ~/.claude/CLAUDE.md
ln -s /etc/pouch/AGENTS.md ~/.codex/AGENTS.md
ln -s /etc/pouch/AGENTS.md ~/.gemini/GEMINI.md
ln -s /etc/pouch/AGENTS.md ~/.config/opencode/AGENTS.md
ln -s /etc/pouch/AGENTS.md ~/.config/amp/AGENTS.md
