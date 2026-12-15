# AGENTS.md: set up inkpilot for your user

This file is a runbook for an AI coding agent (Claude Code or similar). Your user asked you to set up inkpilot (the tablet app is `hc-dash` in the code): a live dashboard of herdr-core agent sessions on a reMarkable 2 tablet. Follow the phases in order. Do each check before each action. Stop at each **HUMAN GATE** and wait for the user.

Run all commands from the repository root, unless a step says otherwise. `RM_HOST` overrides the tablet ssh target in every script (default `root@10.11.99.1`, the standard reMarkable USB address).

Background: [README.md](README.md) (install and usage), [docs/PROTOCOL.md](docs/PROTOCOL.md) (wire protocol), [docs/TAILSCALE.md](docs/TAILSCALE.md) (tailnet link), [docs/FINDINGS.md](docs/FINDINGS.md) (device results and risks).

## Hard rules

Obey these rules in every phase. If a step seems to need a break of a rule, stop and ask the user.

1. **Never type, guess or ask for a password or passcode.** The human types the root SSH password and the tablet passcode. Do not ask the user to paste them into the chat.
2. **Never update the tablet OS, and never start an update.** AppLoad 0.5.3 crash-loops xochitl on OS 3.28 and later. AppLoad 0.6.0 fails on 3.27 and earlier ([docs/FINDINGS.md](docs/FINDINGS.md), Q2). Tell the user to turn off auto-update.
3. **Never run `rm-ssh-over-wlan on`.** It opens root SSH with a password to the whole Wi-Fi network. hc-dash needs only USB or Tailscale.
4. **Never start xovi from systemd** (no unit, no boot hook). On an encrypted tablet this bootloops the device. xovi starts by hand or with tripletap.
5. **Never end the hc-dash backend while the app is open.** AppLoad then runs its terminate path, and xochitl crashes. A crash ends on the passcode screen.
6. **Ask the user to tap "Close app" before each `apps/hc-dash/deploy.sh`.** Do not run `apps/hc-dash/push-ui.sh` while a new backend starts.
7. **Do not restart xochitl** (`systemctl restart xochitl`, `xovi/start`) unless the user agrees. Each restart shows the passcode screen, and only the user can unlock it.
8. **Never send text or keys to the user's real sessions to test.** Only a pen tap on **Send**, **Send drawing** or a key button writes to a terminal. Test with `hc-bridge -demo`. For a live send test, the user makes a throwaway terminal and taps **Send** with the pen. Never use `tools/rm-tap.py` on **Send**, **Send drawing** or a key button while the bridge runs without `-demo`.
9. **Keep the bridge on loopback.** Do not give `-listen` an address other than `127.0.0.1:<port>` (the bridge refuses it). Use `-listen-tailnet` only together with `-allow-peer <tablet-tailnet-ip>`.
10. **Never print, log, paste or commit the token.** Do not `cat` `~/.config/hc-bridge/token` or `/home/root/.config/hc-dash/token`. `deploy.sh` copies the token through a pipe. The `.gitignore` excludes `token`, `*.token` and `bridge.conf`.
11. **Stop only the processes that you started** (the bridge, the tunnel). Do not kill other processes on the host or the tablet.
12. Do not commit or push unless the user asks.
13. **Never install Toltec.** On a current OS it soft-bricks the tablet ([docs/FINDINGS.md](docs/FINDINGS.md), "Key blockers and risks").

Conventions in this file:

- **Expect:** the output that means "pass".
- **HUMAN GATE:** stop, tell the user what to do and why, and wait for the reply.
- **(assumption)**: not verified in this repository. Check it, and tell the user if it differs.
- Placeholders: `<mac-tailnet-ip>`, `<tablet-tailnet-ip>`, `<pid>`, `<tunnel-pid>`. Replace them with real values. Do not write real values into files in the repository.

## Phase 0: detect the host environment

Preconditions and checks. Run each one:

| check | command | expect |
|---|---|---|
| host OS | `uname -s` | `Darwin` (tested) or `Linux` (not tested end to end) |
| Go | `go version` | `go1.27` or later. `bridge/go.mod` declares `go 1.27`; `apps/hc-dash/backend/go.mod` declares `go 1.22`. An older Go with `GOTOOLCHAIN=auto` (the default) downloads 1.27 at the first build. |
| uv | `command -v uvx` | a path. `apps/hc-dash/build.sh` runs `uvx --from pyside6-essentials==6.12.1 pyside6-rcc`. |
| ssh tools | `command -v ssh scp python3 curl tar` | five paths |
| claude CLI | `command -v claude \|\| ls ~/.local/bin/claude` | a path. The bridge looks in `PATH`, then `~/.local/bin/claude`. |
| claude login | `claude -p 'Reply with the word OK'` | `OK`. This uses one small request. No API key is necessary. |
| herdr-core | `ls -l ~/.local/bin/herdr-core \|\| command -v herdr-core` | an executable file |

Actions:

- If Go is older than 1.27, `uvx` is missing, or `claude` is missing or not logged in: tell the user what to install. Do not install system packages without the user's approval.
- **HUMAN GATE** if herdr-core is missing. Tell the user that hc-dash requires herdr-core: the bridge runs `herdr-core connect` to get the sessions. Do not search for it or install it yourself. Ask the user to choose:
  - install herdr-core first, then start again at Phase 0, or
  - continue with a demo-only setup: Phases 1–4 with `hc-bridge -demo`, and skip "Change to real sessions".
- If herdr-core is not at `~/.local/bin/herdr-core`: note its path. Give it to the bridge with `-hc <path>` in all later phases.

## Phase 1: tablet access over USB, and the OS version

**HUMAN GATE: connect the tablet.**

- Ask the user to connect the tablet to this host with a USB cable, and to unlock the tablet.
- Tell the user where the root password is: Settings > Help > Copyrights and licenses > "GPLv3 Compliance" (on OS 3.9–3.18: Settings > About). Source: [docs/FINDINGS.md](docs/FINDINGS.md), Q2.

Precondition: `ping -c 1 -W 2 10.11.99.1` (macOS: `ping -c 1 -t 2 10.11.99.1`). **Expect:** one reply.

Key login check:

```sh
ssh -o BatchMode=yes -o ConnectTimeout=5 root@10.11.99.1 true && echo KEY_OK
```

**Expect:** `KEY_OK`. All scripts (`tunnel.sh`, `deploy.sh`, `rm-screenshot.sh`, `rm-tap.py`, `install-tailscale.sh`) use ssh without a prompt, so key login is necessary.

If the output has `Host key verification failed` or `REMOTE HOST IDENTIFICATION HAS CHANGED`, the host key is new or changed (an OS update or a factory reset changes it). Do not use `StrictHostKeyChecking=no` and do not edit `~/.ssh/known_hosts`. Ask the user to run `ssh root@10.11.99.1` in their own terminal, check the prompt, and accept the key. Then run the check again.

**HUMAN GATE: install an SSH key** (only if the check failed).

- If the user has no key (`ls ~/.ssh/id_*.pub` is empty), ask the user to make one, or ask for approval to run `ssh-keygen -t ed25519`.
- Ask the user to run this in their own terminal and to type the root password at the prompt:

  ```sh
  ssh-copy-id root@10.11.99.1
  ```

- Run the key login check again. (assumption) The tablet's dropbear reads `/home/root/.ssh/authorized_keys`.

OS version check:

```sh
ssh root@10.11.99.1 'cat /etc/version; grep -hE "IMG_VERSION|RELEASE_VERSION" /etc/os-release /usr/share/remarkable/update.conf 2>/dev/null'
```

- [docs/FINDINGS.md](docs/FINDINGS.md) names `cat /etc/version` and records `IMG_VERSION 3.27.3.0`. (assumption) `/etc/version` holds a build number, not the `3.x` version, and `IMG_VERSION` is in `/etc/os-release`. If the grep prints no `3.x` version, ask the user to read Settings > About. Do not guess.
- **Expect:** `3.27.x` (tested on 3.27.3.0). Vellum's AppLoad 0.5.3 accepts `>=3.26 <3.28`.
- If the version is 3.28 or later: **stop.** Tell the user that hc-dash is not tested there and AppLoad 0.5.3 crash-loops xochitl. Do not try to downgrade.
- Ask the user to turn off auto-update in the tablet settings.

## Phase 2: xovi and AppLoad

Checks (paths from `apps/hc-dash/deploy.sh` and [docs/FINDINGS.md](docs/FINDINGS.md)):

```sh
ssh root@10.11.99.1 'ls -d /home/root/xovi /home/root/xovi/exthome/appload; ls /home/root/xovi'
ssh root@10.11.99.1 'P=$(pidof xochitl) && grep -c xovi /proc/$P/maps'
```

- **Expect:** both directories exist, and `/home/root/xovi` holds `start` and `rebuild_hashtable`.
- **Expect:** a count above 0 from the second command. (assumption) xovi loads into xochitl as a preloaded library, so its path shows in the maps while xovi runs.
- Also ask the user: "Does the AppLoad icon show in the tablet sidebar?"

Decide from the checks:

- Both directories exist and the count is above 0: Phase 2 passes. Go to Phase 3.
- The directories exist, but the count is 0: xovi is installed but does not run. xovi is tethered, so a reboot returns the tablet to stock. Go to the "start xovi" gate.
- A directory is missing: go to the "install xovi and AppLoad" gate.

**HUMAN GATE: install xovi and AppLoad** (only if they are missing). Do not install them without the user's explicit approval. Tell the user:

- Risk: the install changes the tablet UI. A missing or stale hashtab crash-loops xochitl. After 4 restarts in 10 min the tablet can reboot. A soft brick is recoverable over USB SSH (`xovi/stock`, or a reboot).
- Backup first. With the user's approval, copy the documents to the host:

  ```sh
  mkdir -p ~/rm-backup && scp -r root@10.11.99.1:/home/root/.local/share/remarkable/xochitl ~/rm-backup/
  ```

- Versions: AppLoad **0.5.3** (arm32) for OS 3.26 and 3.27. Not 0.6.0.
- Method ([docs/FINDINGS.md](docs/FINDINGS.md), M0):
  - With Wi-Fi: install [vellum](https://github.com/vellum-dev/vellum) with its bootstrap script, and check the sha256 that the vellum README gives. Then run `vellum add xovi xovi-extensions qt-resource-rebuilder appload tripletap` (no launcherctl: it conflicts with tripletap). `bootstrap.sh --offline` does not install packages.
  - Without Wi-Fi: copy the arm32 releases of [xovi](https://github.com/asivery/xovi), [rm-xovi-extensions](https://github.com/asivery/rm-xovi-extensions), [AppLoad](https://github.com/asivery/rm-appload) 0.5.3 and [xovi-tripletap](https://github.com/rmitchellscott/xovi-tripletap) with scp, and follow their READMEs. This repository has no install script for them. Show the user each command before you run it.
- `rebuild_hashtable` is interactive and needs a TTY. The user runs it in their own terminal: `ssh -t root@10.11.99.1 /home/root/xovi/rebuild_hashtable`. If the tablet has a passcode, the user unlocks the screen during the rebuild.
- Then go to the "start xovi" gate. Keep a second SSH session open while xovi starts.

**HUMAN GATE: start xovi.** Ask the user to triple-press the power button (with xovi-tripletap), or ask for approval to run `ssh root@10.11.99.1 /home/root/xovi/start`. This restarts xochitl, so the user must unlock the passcode screen after it.

Verification: run the Phase 2 checks again. All must pass before Phase 3.

## Phase 3: build and start the bridge

Actions:

```sh
(cd bridge && go test ./... && go build -o hc-bridge .)
(cd apps/hc-dash/backend && go test ./...)
```

**Expect:** `ok` for each package, and the file `bridge/hc-bridge`. The demo bridge does not need herdr-core or `claude`; handwriting needs `claude`.

Start the bridge in demo mode first. Run it in the background, send its log to a file, and keep its process id. It must keep running for all later phases. The log does not contain the token.

```sh
nohup bridge/hc-bridge -demo > "${TMPDIR:-/tmp}/hc-bridge.log" 2>&1 &
echo $!
```

**Expect** in its log:

- `hc-bridge demo mode: fake sessions, herdr-core is not used`
- `hc-bridge listening on 127.0.0.1:8765`

Verification:

- Token file: `ls -l ~/.config/hc-bridge/token`. **Expect:** mode `-rw-------`. The first start creates it (`bridge/token.go`). The bridge refuses to start if other users can read it.
- Listener: `lsof -nP -iTCP:8765 -sTCP:LISTEN`. **Expect:** `127.0.0.1:8765` only.

If the log shows `token file ... has mode ...`, run `chmod 600 ~/.config/hc-bridge/token`. If it shows `listen: ... address already in use`, an earlier bridge runs. Ask the user before you stop it.

## Phase 4: deploy the app, open the USB tunnel, open the app

Precondition: the app is not open on the tablet. On a first install it cannot be open.

**HUMAN GATE (every deploy after the first):** ask the user to tap **Close app** on the tablet, and wait for the reply.

Deploy:

```sh
apps/hc-dash/deploy.sh
```

`deploy.sh` runs `build.sh` first. The first build downloads `pyside6-essentials` through `uvx`, so it needs network access and can take a few minutes.

**Expect:** `deployed to root@10.11.99.1:/home/root/xovi/exthome/appload/hc-dash`.

- The warning `bridge.conf is absent on the tablet` is normal for a USB-only setup.
- If it prints `note: an old backend still runs on the tablet (pid <pid>)`: tell the user. Only after the user confirms that the app is closed, and only with approval, run `ssh root@10.11.99.1 kill <pid>`. `deploy.sh` marks this step as not yet tested on the tablet.
- If it prints `warning: ... token missing`: run Phase 3 first, then deploy again.

Start the reverse tunnel in the background, and keep its process id. It reconnects by itself.

```sh
nohup bridge/tunnel.sh > "${TMPDIR:-/tmp}/hc-tunnel.log" 2>&1 &
echo $!
```

If your agent tool has its own background mode, you can use it in place of `nohup`. Use the same log files for all later bridge and tunnel starts.

**Expect:** an empty log while it works. `tunnel: ssh to ... exited (...), retry in 3s` means the link failed; examine the cable and the key login.

To stop the tunnel, also stop its ssh child: `pkill -P <tunnel-pid>; kill <tunnel-pid>`. If the ssh child stays, it holds port 8765 on the tablet, and each new tunnel fails with `remote port forwarding failed`.

**HUMAN GATE: open the app.** Ask the user to open AppLoad on the tablet and tap **Agent Dashboard**.

Verification:

```sh
tools/rm-screenshot.sh "${TMPDIR:-/tmp}/rm-screen.png"
```

- The script prints the PNG path. Read the PNG (do not commit it). **Expect:** the header shows `ONLINE · USB`, and demo cards show in **Needs you**, **Running** and **Idle**.
- `xochitl is not running` or `no frame mapping in xochitl`: xochitl crashed or restarts. Ask the user to unlock the tablet.

Change to real sessions:

1. Stop the demo bridge (the process id that you kept).
2. Start `bridge/hc-bridge` without `-demo` in the background (add `-hc <path>` if necessary).
3. Take a screenshot again. **Expect:** the user's herdr-core sessions.

Optional live send test (the user decides):

- The user makes a throwaway terminal in herdr-core, opens its card, writes a short command with the pen, and taps **Send**.
- Never do this in a real session. Never tap **Send** with `tools/rm-tap.py`.

## Phase 5 (optional): Tailscale

Read [docs/TAILSCALE.md](docs/TAILSCALE.md) first. The RM2 kernel has no `/dev/net/tun`, so `tailscaled` runs in userspace mode with a SOCKS5 proxy on `127.0.0.1:1055`.

Preconditions:

- The host is on a tailnet: `tailscale ip -4`. **Expect:** one IP in `100.64.0.0/10`. This is `<mac-tailnet-ip>`. On macOS the `tailscale` CLI may not be in `PATH` with the App Store app; ask the user to read the IP from the Tailscale menu. The bridge accepts only Tailscale addresses (`bridge/listen.go`).
- The tablet is on Wi-Fi. The RM2 cannot join a WPA3-SAE-only network; use WPA2 or WPA2/WPA3 transition mode.
- The tablet clock is correct: `ssh root@10.11.99.1 date`. TLS for Tailscale needs it. `chronyd` syncs it when the tablet is online.

Install (over USB):

```sh
tools/install-tailscale.sh
```

**Expect:** `active`, then a line that starts with `Next (you):`. The script checks the sha256 of the download. Run it again after each tablet OS update, because the update removes the unit file in `/etc`.

**HUMAN GATE: Tailscale login.**

```sh
ssh root@10.11.99.1 /home/root/tailscale/tailscale up --hostname=remarkable --shields-up
```

- `tailscale up` waits until the login completes, so run it in the background and read its output. Show the user the login URL that it prints. The user opens the URL and approves the device. No auth key goes through you.
- If the user prefers, the user runs the command in their own terminal.
- Keep `--shields-up` (the default in this setup): no tailnet peer can connect to the tablet.
- Recommend a tailnet ACL that lets the tablet reach only `<mac-tailnet-ip>:8765`.

Get the tablet IP: `ssh root@10.11.99.1 /home/root/tailscale/tailscale ip -4`. This is `<tablet-tailnet-ip>`.

Restart the bridge with the tailnet listener (stop your earlier bridge first):

```sh
bridge/hc-bridge -listen-tailnet <mac-tailnet-ip>:8765 -allow-peer <tablet-tailnet-ip>
```

Write `bridge.conf` on the tablet. **HUMAN GATE:** ask the user to tap **Close app** first.

```sh
HC_BRIDGE_ADDR=<mac-tailnet-ip>:8765 apps/hc-dash/deploy.sh
```

**Expect:** `wrote /home/root/.config/hc-dash/bridge.conf (addr=<mac-tailnet-ip>:8765 socks=127.0.0.1:1055)`.

Failover test (**HUMAN GATE**, the user does it):

1. The user opens the app. The header shows `ONLINE · USB`.
2. The user unplugs the USB cable.
3. In about 2 s, the header shows `ONLINE · TAILSCALE` ([docs/TAILSCALE.md](docs/TAILSCALE.md), tested). Screenshots need USB, so the user reads the header.
4. The user plugs the cable in again.

## Phase 6 (optional): run the bridge as a service

**macOS (tested):** `bridge/hc-bridge.plist` is a LaunchAgent template.

```sh
(cd bridge && go build -o ~/.local/bin/hc-bridge .)
sed "s|__HOME__|$HOME|g" bridge/hc-bridge.plist > ~/Library/LaunchAgents/local.hc-bridge.plist
```

- With Tailscale: replace `__MAC_TAILNET_IP__` and `__TABLET_TAILNET_IP__` in the copy in `~/Library/LaunchAgents/`.
- USB only: delete the two `-listen-tailnet` / `-allow-peer` pairs from that copy.
- If herdr-core is not at `~/.local/bin/herdr-core`, add `-hc` and its path to `ProgramArguments`.
- Stop your own background bridge first, so port 8765 is free.
- Check the edited copy: `plutil -lint ~/Library/LaunchAgents/local.hc-bridge.plist`. **Expect:** `OK`, and no `__` placeholder left (`grep __ ~/Library/LaunchAgents/local.hc-bridge.plist` prints nothing).

```sh
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/local.hc-bridge.plist
```

Verification: `tail ~/Library/Logs/hc-bridge.log` shows `hc-bridge listening on 127.0.0.1:8765`. After a rebuild, run `launchctl kickstart -k gui/$(id -u)/local.hc-bridge`. If `bootstrap` fails with error 5, the agent is already loaded: run `launchctl bootout gui/$(id -u)/local.hc-bridge` (it stops the bridge), then `bootstrap` again.

**Linux (not tested):** a systemd user unit is a suggestion only. Tell the user it is untested. Example `~/.config/systemd/user/hc-bridge.service`:

```ini
[Unit]
Description=hc-bridge

[Service]
ExecStart=%h/.local/bin/hc-bridge
Environment=PATH=%h/.local/bin:/usr/local/bin:/usr/bin:/bin
Restart=on-failure
RestartSec=10

[Install]
WantedBy=default.target
```

For Tailscale, add `-listen-tailnet <mac-tailnet-ip>:8765 -allow-peer <tablet-tailnet-ip>` to `ExecStart`. Then `systemctl --user daemon-reload && systemctl --user enable --now hc-bridge`, and examine `journalctl --user -u hc-bridge`.

The USB tunnel (`bridge/tunnel.sh`) has no service template. Run it in a terminal while the tablet is on USB.

## Phase 7: development loop and troubleshooting

Development loop (README, "Development loop"):

- UI change: `apps/hc-dash/push-ui.sh` copies `ui/Dash.qml`. The backend sees the new mtime and the UI reloads in about 0.3 s. No xochitl restart.
- Backend change: `apps/hc-dash/deploy.sh` (Phase 4 gates apply).
- Screen: `tools/rm-screenshot.sh [out.png]` (default `/tmp/rm-screen.png`, screen 1404x1872).
- Tap: `tools/rm-tap.py X Y`, swipe: `tools/rm-tap.py X Y X2 Y2` (screen pixels). Use it only in demo mode for buttons that write (Hard rule 8).
- Tests: `go test ./...` in `bridge/` and in `apps/hc-dash/backend/`.
- All tools accept `RM_HOST`.

Troubleshooting:

| symptom | cause and fix |
|---|---|
| An old UI shows after `push-ui.sh` | xochitl caches QML by URL until it restarts. `apps/hc-dash/ui/main.qml` adds a per-run stamp. Push again until the reload counter passes the old value, or ask the user for a xochitl restart. |
| Header stays `CONNECTING` | Usually a stale USB tunnel. Stop the `tunnel.sh` that you started, with its ssh child (Phase 4), and start it again. Check that the bridge runs. |
| `OFFLINE: bridge unreachable (is the USB tunnel up?)` | The tunnel or the bridge is down. Check both. |
| `OFFLINE: bridge unreachable over USB and Tailscale` | Also check `tailscale status` on the host, and `ssh root@10.11.99.1 /home/root/tailscale/tailscale status`. |
| `OFFLINE: the bridge closed the link (bad token?)` | The tablet token differs from the host token. Close the app and run `deploy.sh` again. |
| `OFFLINE: no token on the tablet` | Start the bridge once (Phase 3), then run `deploy.sh`. |
| `OFFLINE: bridge.conf: addr needs socks` | `bridge.conf` has no `socks=` line. Run `deploy.sh` again with `HC_BRIDGE_ADDR`. |
| `OFFLINE: no answer from the bridge for ... s` | The link stalled, often after the tablet slept. The backend reconnects with a backoff. |
| Passcode screen after a crash | xochitl crashed. Only the user can unlock it. It sleeps after about 1 min and stops Wi-Fi, so the tablet leaves the tailnet. Ask the user to unlock it soon. |
| AppLoad icon is gone after a reboot | xovi is tethered. Start it again (Phase 2 gate). |
| No xovi or a crash loop after an OS update | Do not try to fix it alone. Tell the user. The hashtab and maybe AppLoad need an update ([docs/FINDINGS.md](docs/FINDINGS.md), "Key blockers and risks"). |
| Drawing page says `cannot take files: run hc machine update` | The remote machine's herdr-core has no `terminal.put`. The user updates it. |
