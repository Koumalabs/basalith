#!/usr/bin/env bash
# tui.sh: in the VM. Drives the full-screen interface of "basalith install"
# in a real terminal (tmux, 110x45, 256 colors), without an interactive TTY:
#   tui.sh start <basalith install args...>    starts the interface (as root)
#   tui.sh keys <tmux keys...>                 sends keys (for example Enter, C-c, 'p')
#   tui.sh type <text>                         types a literal text
#   tui.sh secret < file                       types the content of standard input
#                                              (never on the command line:
#                                              sudo logs its arguments)
#   tui.sh shot <file>                         captures the screen (with ANSI colors) + timestamp
#   tui.sh plain                               captures the screen without colors (stdout)
#   tui.sh cursor                              cursor position and visibility
#   tui.sh stop                                closes the session
set -euo pipefail
S=basalith-tui
case "${1:-}" in
start)
  shift
  sudo tmux kill-session -t $S 2>/dev/null || true
  cmd="$HOME/basalith install $*; rc=\$?; echo; echo \"[e2e] exit code: \$rc\"; date -u +%FT%TZ; sleep 86400"
  sudo env TERM=xterm-256color COLORTERM=truecolor tmux new-session -d -s $S -x 110 -y 45 "$cmd"
  sudo tmux set-option -t $S remain-on-exit on >/dev/null
  date -u +%FT%TZ ;;
keys) shift; sudo tmux send-keys -t $S "$@" ;;
type) shift; sudo tmux send-keys -t $S -l "$*" ;;
secret) tr -d '\n' | sudo tmux load-buffer -b e2e - && sudo tmux paste-buffer -d -b e2e -t $S ;;
shot) { date -u +%FT%TZ; sudo tmux capture-pane -t $S -e -p; } > "${2:?file}"; echo "screen: $2" ;;
plain) sudo tmux capture-pane -t $S -p ;;
cursor) sudo tmux display-message -t $S -p 'cursor x=#{cursor_x} y=#{cursor_y} visible=#{cursor_flag}' ;;
stop) sudo tmux kill-session -t $S ;;
*) echo "usage: $0 start|keys|type|shot|plain|cursor|stop" >&2; exit 2 ;;
esac
