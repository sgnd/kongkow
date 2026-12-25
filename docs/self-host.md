# Run the scheduler yourself

Scheduled posts (`kongkow post publish NAME --to CHANNEL --at TIME` or
`--next-slot`) are sent by `kongkow schedule start`. Run it on your own
computer or server, so posts go out on time without any cloud service.

## The scheduler

```bash
kongkow schedule start            # every minute until stopped
kongkow schedule start --every 5m
kongkow schedule start --once     # one round, for cron
kongkow schedule stop             # the running one finishes its round and exits
```

- It sends every due item now, then checks again every `--every` (at
  least 10 seconds).
- Before each round it tests the credential of every channel with a due
  item; a bad one fails those items without sending.
- It prints one envelope for each round in which an item ran.
- A failed item does not stop it and is never retried by itself; it writes
  a `NOTICE` line, and `kongkow schedule list --status failed` shows why.
- An item for a protected channel is sent when a person said yes to it
  (`post publish ... --yes`, or `schedule edit ID ... --yes` while it is
  pending) and the post has not changed since: its name, title, body, media
  list, alt texts and the bytes of each image file. Kongkow keeps a digest of
  these with the yes and compares it before sending. Otherwise the item
  fails and says how to publish the post again. The scheduler needs no
  `--yes` of its own, and its `--yes` does not count.
- Image files are read at the path the post names. Kongkow keeps each
  `--media` path, and the `--dir` of a file channel, as a full path, so the
  scheduler finds them from any folder. An image moved after that does not
  match the yes, and the item fails.
- One scheduler runs per data folder: a second gets `SCHEDULER_RUNNING`.
  `kongkow status` says whether one runs and when its last round was. A
  scheduler that starts while many `status` checks run at once can read as
  not running for a moment, and a `kongkow schedule stop` in that moment
  answers that none runs and stops nothing; run it again.
- Ctrl-C, SIGTERM or `kongkow schedule stop` stops it.

The machine needs the same `~/.kongkow` as the one where you wrote the
posts. If the vault has a passphrase, the scheduler needs
`KONGKOW_VAULT_PASS` in its environment; keep that in a file only your user
can read.

## macOS: launchd

Save as `~/Library/LaunchAgents/xyz.kongkow.scheduler.plist`, with the path
from `which kongkow`, and your user name for `YOU` (launchd does not read
`~`). The log goes to your own `~/Library/Logs`, which other accounts on the
Mac cannot read; it names posts, channels and links.

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>xyz.kongkow.scheduler</string>
  <key>ProgramArguments</key>
  <array>
    <string>/usr/local/bin/kongkow</string>
    <string>schedule</string><string>start</string>
    <string>--every</string><string>1m</string>
    <string>-o</string><string>json</string>
  </array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>StandardOutPath</key><string>/Users/YOU/Library/Logs/kongkow-scheduler.log</string>
  <key>StandardErrorPath</key><string>/Users/YOU/Library/Logs/kongkow-scheduler.log</string>
</dict>
</plist>
```

```bash
launchctl load ~/Library/LaunchAgents/xyz.kongkow.scheduler.plist
```

## Linux: systemd (user service)

Save as `~/.config/systemd/user/kongkow-scheduler.service`:

```ini
[Unit]
Description=kongkow scheduler

[Service]
ExecStart=%h/.local/bin/kongkow schedule start --every 1m -o json
Restart=on-failure
# EnvironmentFile=%h/.config/kongkow/scheduler.env   # KONGKOW_VAULT_PASS, mode 0600

[Install]
WantedBy=default.target
```

```bash
systemctl --user enable --now kongkow-scheduler
loginctl enable-linger "$USER"   # keep it running after you log out
```

## After an update

A scheduler that Kongkow v1.0.0 or older started keeps running after you
install a newer one, but the new `kongkow status` reads it as not running,
and `kongkow schedule stop` answers that none runs, until it is restarted. A
second scheduler is still refused. Restart it once after the update:

```bash
launchctl kickstart -k gui/$(id -u)/xyz.kongkow.scheduler   # macOS: launchd
systemctl --user restart kongkow-scheduler                 # Linux: systemd
```

A scheduler you run by hand: stop it with Ctrl-C in its terminal (the new
`kongkow schedule stop` cannot see it), then run
`kongkow schedule start --every 1m` again.

## After an update from v0.3.0

The scheduler of v0.3.0 was `kongkow post status --run --every 1m`. Stop it
before you update: the first command of v0.4.0 moves the store, and a
scheduler that still runs the old version would not see the moved items.
Then change the line in the plist or the unit file to `schedule start` as
above, and load it again.

## Check it

```bash
kongkow status
kongkow schedule list
kongkow doctor        # warns about an item stuck running
kongkow audit list --limit 10
```
