# cmux roadmap

Running list of ideas and deferred work, roughly ordered.

## Next up

- ~~Resizable splits (windows + panes)~~ — done: tmux-modelled windows
  containing split panes; binds mirror ~/.tmux.conf (`-`/`|`/`C-d`/`C-f`
  splits into the focused pane's cwd, `h/j/k/l` focus, repeatable
  `C-q/C-w/C-e/C-r` resize with true tmux border semantics, `z` zoom,
  `c`/`C-c` new window). Layout tree + all geometry live in the daemon
  (survives detach); the window list rolls panes up (`⊞N`, worst-status
  glyph); split panes are ephemeral on exit (collapse+reap), a window's
  last pane lingers as done.
- ~~Restore across daemon restarts~~ — done: continuous debounced snapshot
  (windows/layout/names/cwds/args/sessionIds) to state.json; a fresh daemon
  holds the pre-restart snapshot in memory and `cmux restore` rebuilds
  everything with `claude --resume <sessionId>` per pane (empty-daemon
  guard; panes without a recorded session respawn fresh).
- ~~Scrollback~~ — done: `C-a [` browses the focused pane's scrollback
  (daemon-side render off x/vt's Scrollback; `scroll_op` protocol message);
  j/k/arrows line, C-u/C-d half page, PgUp/PgDn page, g/G ends, q/Esc back
  to live. New output keeps the view pinned tmux-style. Search (`/`) and
  copy-mode selection later.
- ~~Waiting age~~ — done: the daemon stamps when a pane enters waiting;
  list + statusbar show `◐ dedupe (permission 4m)` and the fleet indicator
  carries the oldest wait (`◐ 2 waiting 12m`).
- ~~Usage threshold hook event~~ — done: `usage.threshold` on events.sock
  when 5h/weekly crosses 80%/95% on the way up (once per crossing, re-arms
  on window reset); hooks get CMUX_METER/CMUX_PCT/CMUX_THRESHOLD and the
  default config ships a notify-usage hook.
- **Mouse, phase 1** — wheel = scrollback, click = focus pane / list row.
- ~~Window cycling + terminal windows~~ — done: `C-a n`/`C-a p` cycle
  next/previous window (n is no longer a new-window alias); `C-a N` /
  `cmux new --shell` opens a plain `$SHELL` window (shows as `$ shell`,
  restores without --resume).
- **Pane-level extras** — swap panes (tmux `{`/`}`), break pane to its own
  window, `cmux ls -w` window summary view, per-pane kill from the list.

- ~~Expanded session list with hover preview~~ — done: the list widens to
  50 cols while browsing, hovering an instance live-previews its grid
  (250ms cadence) at its existing size, and no PTY is ever resized by
  browsing (view-side clipping only).

- ~~Claude usage limits in the status bar~~ — done: the daemon polls the
  same `api.anthropic.com/api/oauth/usage` endpoint the CLI's /usage screen
  uses (Claude Code's own on-disk cache proved days stale), authenticated
  with the CLI's stored OAuth token, 60s cadence with 10m backoff on
  failure. `5h N% · wk N%` on the status bar (orange ≥80%, red ≥95%) and a
  `usage:` line under `cmux ls`. Absent without credentials; `CMUX_NO_USAGE=1`
  opts out.
- ~~Current model in the status bar~~ — done (read from the transcript's
  assistant records; sidechains ignored).

## Later

- **Copy-mode selection + search** — scrollback ships view-only; tmux-style
  `/` search and visual selection/yank are the natural next layer.
- **Mouse support** — needs coordinate translation for the pane offset and
  mouse-mode passthrough.
- **Multiple simultaneous clients** — protocol already frames per-conn;
  daemon currently enforces last-attach-wins.
- **GNOME dropdown click-to-focus** — implement the D-Bus `Focus(name)`
  method (currently NotSupported) + attach/focus from the bridge.
- **Configurable prefix key** — `--prefix` / config; currently Ctrl-a
  constant.
- **`cmux notify` subcommand** — manages notify-send replace-ids internally
  so the default hook doesn't need `sh -c` + an idfile.
- **Log rotation** — daemon.log / client.log grow unbounded; size-cap and
  rotate once real usage shows it matters.
- **Real cursor + blink** — bubbletea v2/ultraviolet render the terminal
  cursor natively; revisit when v2 is stable.

## Upstream

- Report the `charmbracelet/x/vt` data race: `Close()` writes the unsynced
  `closed` flag that `Read`/`Write` check (cmux works around it by never
  closing the emulator).
