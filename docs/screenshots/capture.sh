#!/bin/bash
# Run from the repository root on macOS with tmux 3.8+, Python 3 and Pillow.
set -euo pipefail
out="docs/screenshots/job.png"
env -i PATH="$PATH" LANG=en_US.UTF-8 TERM=xterm-256color TMPDIR="${TMPDIR:-/tmp}" bash <<'DEMO' | "${PYTHON:-python3}" -c '
import sys
from PIL import Image, ImageDraw, ImageFont

lines = sys.stdin.read().rstrip().splitlines()
assert any("Label: demo.job" in line for line in lines)
assert any("Hour=9 Minute=0" in line for line in lines)

size = 17
font = ImageFont.truetype("/System/Library/Fonts/Menlo.ttc", size)
height = size + 8
image = Image.new("RGB", (1200, 64 + height * len(lines)), "#151b26")
draw = ImageDraw.Draw(image)
for n, line in enumerate(lines):
    color = "#dbe5f4"
    if "── " in line or "›" in line:
        color = "#79dfc1"
    elif n == 0 or n >= len(lines) - 2:
        color = "#8ac5ff"
    assert draw.textlength(line, font=font) <= 1136
    draw.text((32, 28 + n * height), line, font=font, fill=color)
image.save(sys.argv[1])
' "$out"
set -eu
repo=$(pwd)
HOME=$(mktemp -d)
export HOME
export XDG_CONFIG_HOME="$HOME/.config" PS1='$ ' SHELL=/bin/sh
unset TMUX TMUX_PANE
cd "$HOME"
socket=demo-${HOME##*/}
t() { tmux -u -L "$socket" -f /dev/null "$@"; }
trap 't kill-server 2>/dev/null || true; rm -rf -- "$HOME"' EXIT
mkdir -p "$XDG_CONFIG_HOME/tui-plist-editor"
t new-session -d -s demo -n overview -x 108 -y 24 '/bin/sh -i'
t set -g status off
sock=$(t display-message -p '#{socket_path}')
umask 077
printf '%s\n' 'scope: user-agent' 'enabled: false' 'job:' '  Label: demo.job' '  DisplayName: Daily Check' '  WorkingDirectory: /tmp' '  ProgramArguments:' '    - /usr/bin/true' '  StartCalendarInterval:' '    Hour: 9' '    Minute: 0' > "$XDG_CONFIG_HOME/tui-plist-editor/demo.job.yaml"
t send-keys 'exec tui-plist-editor --lang en' Enter
sleep 1
t send-keys Tab
sleep 0.5
t capture-pane -p
DEMO
