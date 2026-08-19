# cmux

A tmux-style multiplexer purpose-built for [Claude Code](https://claude.com/claude-code)
instances. A daemon spawns and owns each `claude` on a PTY; instances survive
your terminal closing; a thin client attaches over a unix socket and shows
the focused instance's live terminal next to a sidebar of every instance and
its status — working, waiting on input (and on what), idle, done, crashed.

```
┌─────────────────────────────┬──────────────────────────┐
│ $ claude                    │ INSTANCES                │
│ > fixing the dedupe test…   │ 1*● fuse-ui          12m │
│ ⏺ Running tests…            │ 2 ◐ dedupe (permiss…  3m │
│                             │ 3 ● sftp             41m │
│ [live, fully interactive]   │ 4 ○ pkg-node          1h │
│                             │──────────────────────────│
│                             │ 2 working · 1 waiting    │
├─────────────────────────────┴──────────────────────────┤
│ fuse-ui · working · ctx 48k · out 12k · 3% · 412M  4 in│
└─────────────────────────────────────────────────────────┘
```

Status comes from two layers: cmux's own child supervision (always works),
optionally enriched from Claude Code's own local state when present — the
live session registry (`~/.claude/sessions`) for busy / waiting-on-what /
idle and claude's ai-generated session title, and the transcript files for
token usage. No hooks, statusline config, or any other Claude Code setup is
required.

The bottom status bar shows the focused instance's vitals — status, model,
context size, output tokens this session, CPU and memory of its process
tree — and, on the right, fleet aggregates plus your account's rate-limit
meters (`5h 49% · wk 34%`, the same numbers as Claude Code's `/usage`,
polled once a minute with the CLI's own stored OAuth token; coloring warns
at 80% and 95%). The meters disappear on machines without Claude Code
credentials; set `CMUX_NO_USAGE=1` to turn the polling off entirely.

## Install

```sh
make install    # builds and installs ~/.local/bin/cmux
```

## Use

```sh
cmux new                 # start an instance in the current directory, attach
cmux new -n api -- -r    # named, extra args passed to claude
cmux new --shell         # a plain terminal window instead of claude
cmux                     # attach (boots the daemon if needed)
cmux ls                  # list instances
cmux attach api          # attach focused on one
cmux rename api checkout # rename one (names and claude titles both resolve)
cmux kill api            # terminate one (or remove an exited one)
cmux kill-server         # stop everything
cmux restore             # after a daemon restart: rebuild every window and
                         # split, resuming each claude via --resume
cmux attach --raw        # raw passthrough escape hatch (no sidebar)
```

Keys while attached (prefix is **Ctrl-a**):

cmux thinks in **windows and panes**, tmux-style: a window is a split
arrangement of panes (one claude each), and it is what the list shows,
`1-9` jumps to, and rename/kill/preview act on. Split windows list each
pane as an indented sub-row with its own status glyph, `▸` marking the
pane holding input focus; the same pane's borders render in the accent
colour and the status bar names it next to the window chip. The bindings
mirror a tmux config: splits open a fresh claude in the focused pane's cwd.

| Keys | Action |
|---|---|
| `C-a d` | detach (windows keep running) |
| `C-a s` / `C-a Tab` | window list: widens for full titles, hover live-previews — without resizing anything (`j/k` move, `Enter` focus, `r` rename, `x` kill, `Esc`/`q` back) |
| `C-a 1`–`9` | focus window N |
| `C-a c` / `C-a C-c` | new claude window in the client's cwd |
| `C-a N` | new terminal window (`$SHELL`) instead of claude |
| `C-a n` / `C-a p` | next / previous window |
| `C-a -` / `C-a C-d` | split below (new claude in the focused pane's cwd) |
| `C-a \|` / `C-a C-f` | split right |
| `C-a h/j/k/l` | move pane focus (also with ctrl held) |
| `C-a C-q/C-w/C-e/C-r` | resize pane left/down/up/right by 10 — repeatable within 500ms without re-pressing the prefix |
| `C-a z` | zoom the focused pane (toggle) |
| `C-a [` | scrollback on the focused pane: `j/k`/arrows line, `C-u/C-d` half page, `PgUp/PgDn` page, `g/G` oldest/newest, `q`/`Esc` back to live |
| `C-a r` | force repaint |
| `C-a C-a` | send a literal Ctrl-a |

## Events & hooks (plugins)

The daemon exposes a JSON-lines plugin surface on
`$XDG_RUNTIME_DIR/cmux/events.sock`:

```sh
printf '{"v":1,"op":"state"}\n'     | nc -U $XDG_RUNTIME_DIR/cmux/events.sock
printf '{"v":1,"op":"subscribe"}\n' | nc -U $XDG_RUNTIME_DIR/cmux/events.sock
```

`subscribe` streams a `daemon.snapshot` then `instance.created` /
`instance.status_changed` / `instance.exited` / `instance.removed` /
`daemon.heartbeat` / `usage.threshold` events; every instance event carries
the full instance snapshot, so consumers can be stateless. `usage.threshold`
is daemon-scoped: it fires when a rate-limit meter crosses 80% or 95% on the
way up, once per crossing, re-arming when the window resets.

Exec hooks live in `~/.config/cmux/config.toml` (written with commented
defaults on first daemon start): desktop notification + sound when an
instance starts waiting on input, critical notification on crash, and a
heads-up when a usage meter crosses 80%/95% (an existing config keeps its
hooks — copy the `notify-usage` entry from the defaults to add it). Hooks get
`CMUX_*` env vars and the event JSON on stdin; debounce and cooldown keep
flapping statuses from spamming. `SIGHUP` the daemon (or restart it) to
reload. See the file itself for the format.

## GNOME Shell top bar

`cmux gnome-bridge` mirrors daemon state onto the session D-Bus
(`io.github.hjfitz.cmux`); the bundled GNOME Shell 46 extension shows
`✳ running·waiting` in the top bar with a per-instance dropdown. See
[gnome-extension/README.md](gnome-extension/README.md).

```sh
make install-units       # bridge as a systemd user service
make install-extension   # symlink + enable the extension (log out/in once)
```

## Configuration knobs

| Env | Meaning |
|---|---|
| `CMUX_CLAUDE_BIN` | command to host (default `claude` from PATH) |
| `CMUX_RUNTIME_DIR` | socket/lock dir (default `$XDG_RUNTIME_DIR/cmux`) |
| `CMUX_STATE_DIR` | daemon log dir (default `$XDG_STATE_HOME/cmux`) |
| `CMUX_CONFIG` | hooks config path (default `$XDG_CONFIG_HOME/cmux/config.toml`) |
| `CLAUDE_CONFIG_DIR` | where Claude Code's registry lives (default `~/.claude`) |

## Logs

`$XDG_STATE_HOME/cmux/` (usually `~/.local/state/cmux/`) holds `daemon.log`
(daemon lifecycle, instance starts/exits, hook failures, panic stacks) and
`client.log` (attach/detach lifecycle, connection errors, client panic
stacks). Look there first when anything misbehaves.

## Notes

- The daemon is the durability boundary: if it dies, its instances die with
  it (their PTYs close) — the same trade tmux makes. The escape hatch is
  `cmux restore`: the daemon continuously snapshots windows, layouts, and
  each pane's claude session id to the state dir, and a fresh daemon can
  rebuild the whole arrangement with `claude --resume` per pane. Daemon
  goroutines are panic-guarded so one broken instance or connection can't
  take the rest down.
- A client that falls behind under heavy output stales briefly and is healed
  with a fresh snapshot — it is never disconnected for being slow.
- One attached client at a time; a new attach evicts the old (tmux-style
  last-attach-wins).
- The terminal emulator is `charmbracelet/x/vt` behind a small adapter;
  `cmux attach --raw` bypasses compositing entirely if fidelity ever
  misbehaves, and `C-a r` forces a full repaint.
- Scrollback lives in the daemon's emulator (10k lines per pane, main
  screen only — full-screen apps on the alt screen don't accumulate any,
  same as tmux). While scrolled, new output keeps the view pinned to the
  content you're reading.
- Mouse reporting is not in v1.

## Development

```sh
make test      # unit + integration (spawns real PTYs with a fake claude)
make vet lint  # golangci-lint via make tools
```
