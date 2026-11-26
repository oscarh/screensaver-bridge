# screensaver-bridge

Provides `org.freedesktop.ScreenSaver` on the session bus for compositors
without a desktop shell, such as sway, so that applications that lock
themselves when the screen locks notice it.

Bitwarden, for one, offers its "On system lock" vault timeout on Linux only
when it can call `GetActive` on `org.gnome.ScreenSaver` or
`org.freedesktop.ScreenSaver`, and locks when one of them emits
`ActiveChanged`. Under sway nothing provides either, so the vault, and the
SSH keys in its agent, stay unlocked while the screen is locked.

## How it works

`screensaver-bridge daemon -- swaylock -c 000000` owns the bus name and
runs the locker when asked to lock:

1. it starts the locker with `--ready-fd` and emits `ActiveChanged(true)`
   right away, so listeners lock without waiting for the locker
2. `Lock` returns once the locker reports that the session is locked, so a
   `before-sleep` hook can rely on it
3. when the locker exits, that is on unlock, it emits
   `ActiveChanged(false)`

It also sets logind's `LockedHint` for the session, so `loginctl` and other
tools that ask logind see the lock.

`screensaver-bridge lock` asks the daemon to lock and waits until it has.
It exits 3 when nothing locks the screen or is about to: no daemon runs,
or its locker gave up or could not start. Only then is it safe to run a
locker directly; on other errors, such as a timeout, the daemon's locker
may still be starting, and a second one would race it:

```sh
#!/bin/sh
screensaver-bridge lock
[ $? -eq 3 ] && exec swaylock -f -c 000000
```

If the locker crashes or is killed while locked, sway keeps the session
locked, so the bridge keeps reporting it locked; the next `lock` starts a
new locker to take over.

Implemented methods: `GetActive`, `GetActiveTime`, `SetActive` (true
locks; false cannot unlock and returns false) and `Lock`, on both
`/org/freedesktop/ScreenSaver` and `/ScreenSaver`. `Inhibit` is not
implemented: answering it without being able to stop the idle daemon would
only pretend to work.

The locker must support `--ready-fd` and must not daemonize; swaylock
1.8 does both.

## Sway config

```
exec ~/.local/bin/screensaver-bridge daemon -- swaylock -c 000000
exec swayidle -w \
    timeout 300 '~/.local/bin/lock' \
    before-sleep '~/.local/bin/lock' \
    lock '~/.local/bin/lock'
```

where `~/.local/bin/lock` is the script above. With the `lock` event,
`loginctl lock-session` locks through the bridge as well.

An application that looked for the service before the daemon started may
need a restart to notice it.

## Commands

| Command                     | Action                                               |
|-----------------------------|------------------------------------------------------|
| `daemon [--] LOCKER [ARGS]` | Own the bus name and lock with LOCKER                |
| `lock`                      | Lock through the daemon; returns once locked         |
| `status`                    | Print whether the screen is locked, and for how long |
| `version`                   | Print the version                                    |

## Build

```
make test
make install    # builds and installs to ~/.local/bin
```
