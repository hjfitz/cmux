# cmux GNOME Shell extension

Shows cmux instance counts in the top bar — `✳ running·waiting` — with a
dropdown listing every instance and its status. Data comes from the
`cmux gnome-bridge` D-Bus service (`io.github.hjfitz.cmux`), which mirrors
the daemon's events.sock; the indicator greys out when the bridge or daemon
is down.

## Install

```sh
make install            # cmux binary → ~/.local/bin
make install-units      # bridge as a systemd user service (enabled + started)
make install-extension  # symlinks the extension + enables it
```

GNOME Shell only loads new extension **code** at session start: log out and
back in once after the first install (on Wayland `Alt+F2 r` is unavailable).

## Development loop

Iterate against a nested shell instead of logging out repeatedly:

```sh
dbus-run-session -- gnome-shell --nested --wayland
```

Debugging:

```sh
journalctl -f -o cat /usr/bin/gnome-shell        # extension errors
gdbus introspect --session --dest io.github.hjfitz.cmux \
  --object-path /io/github/hjfitz/cmux            # bridge surface
gdbus monitor --session --dest io.github.hjfitz.cmux   # live property changes
```
