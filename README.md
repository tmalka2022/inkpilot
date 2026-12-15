# inkpilot: steer your coding agents from a reMarkable 2

inkpilot shows your herdr-core coding-agent sessions on a reMarkable 2 e-ink tablet. A small bridge on your Mac (or Linux host) reads the sessions from herdr-core and sends them to an AppLoad app on the tablet. Tap a session card to open a page with its live terminal. Write a prompt with the pen, and the host transcribes it with the `claude` CLI. Nothing goes to the terminal until you tap **Send**.

The tablet app is named `hc-dash` in the code (AppLoad id, paths and scripts).

<p align="center">
  <img src="docs/img/screens/dashboard.png" width="32%" alt="Dashboard grouped as Needs you, Running and Idle">
  <img src="docs/img/screens/session-permission.png" width="32%" alt="Session page with a permission prompt">
  <img src="docs/img/screens/quick-keys.png" width="32%" alt="Quick keys for Claude Code">
</p>

<sub>Screenshots from the tablet in demo mode (`hc-bridge -demo`): the sessions are fake.</sub>

**Features**

- Live dashboard, grouped as **Needs you**, **Running** and **Idle**. Status and turn updates arrive as they happen.
- Session page with the live terminal of that session.
- Handwritten prompt: pen ink goes to the host, `claude -p` transcribes it, the page shows the transcript, and you tap **Send**.
- **Send as drawing:** the agent gets your sketch as a PNG, not as text. Good for diagrams, UI layouts and arrows. The page shows the exact line that **Send drawing** pastes.
- Quick keys for Claude Code: Esc, Enter, Up, Down, Tab, Shift+Tab, 1, 2, 3 and Ctrl+C (Ctrl+C needs a second tap).
- **Hide pad** gives the terminal the full height.
- Landscape mode (**Rotate**): 4 card columns, and a full-width terminal on the session page.
- Demo mode (`hc-bridge -demo`): fake sessions in all states, without herdr-core. Good for screenshots and trials.
- Palm rejection: the pad draws only from the Wacom digitizer (`/dev/input/event1`), so palm touches leave no ink.
- Optional Tailscale link, with a Connect / Disconnect button in the header ([docs/TAILSCALE.md](docs/TAILSCALE.md)).

## Set up with a coding agent

You can let your coding agent (Claude Code or similar) do the setup. Connect the tablet with USB, clone this repository (`git clone https://github.com/tmalka2022/inkpilot.git`), open an agent session in the clone, and give it a prompt like this one:

> Set up hc-dash for me. Follow AGENTS.md phase by phase, and stop at each human gate.

[AGENTS.md](AGENTS.md) is the runbook for the agent. It checks the host and the tablet, builds and starts the bridge, deploys the app, and stops when it needs you. You type all passwords and the tablet passcode, you open the app, and you tap **Send**. The agent asks before it installs xovi and AppLoad, never updates the tablet OS, and never sends text to your real sessions to test. Some agents do not load `AGENTS.md` by themselves, so name it in the prompt.

## How it works

![Architecture](docs/img/architecture.png)

Three parts work together:

1. **herdr-core** (on the host) runs the coding-agent sessions. It reports status changes and gives the terminal text.
2. **hc-bridge** (on the host, Go) talks to herdr-core over `herdr-core connect` (JSON-RPC on stdio). It sends sessions and screens to the tablet, transcribes handwriting with `claude -p`, and is the only part that can write to a terminal.
3. **hc-dash** (on the tablet) is an AppLoad app: a small Go backend (static armv7) and a QML UI inside xochitl. The backend links to the bridge, reads the pen, and controls Tailscale.

The link between the tablet and the host is one of two:

- **USB:** `bridge/tunnel.sh` opens `ssh -R 8765`, so the tablet reaches the bridge at `127.0.0.1:8765`.
- **Tailscale:** `tailscaled` runs in userspace mode on the tablet with a SOCKS5 proxy. The backend tries USB first, then the tailnet.

### From pen to prompt

![From pen to prompt](docs/img/pen-to-prompt.png)

- The backend reads the Wacom digitizer (`/dev/input/event1`, about 540 Hz) and sends batches of points to the UI. Touch input does not draw, so a palm leaves no ink.
- After a 4 s pause, the UI sends the strokes to the bridge. The bridge draws them as a PNG and runs `claude -p --model sonnet` on it.
- The tablet shows the transcript. Only a pen tap on **Send** sends it, and only the exact text that you saw.

### The bridge

![Bridge safety](docs/img/bridge-safety.png)

Each request from the tablet goes through these checks, in this order: the peer lock (tailnet only), the token, then the check for the request type (the send guard, or the key allowlist and the open page). See [Security model](#security-model).

The wire protocol is in [docs/PROTOCOL.md](docs/PROTOCOL.md). Research notes and device results are in [docs/FINDINGS.md](docs/FINDINGS.md).

## Requirements

**Tablet**

- reMarkable 2 on OS 3.27.x (tested on 3.27.3.0).
- [xovi](https://github.com/asivery/xovi) with [AppLoad](https://github.com/asivery/rm-appload) 0.5.3. [xovi-tripletap](https://github.com/rmitchellscott/xovi-tripletap) is useful to start xovi after a reboot.
- Root SSH over USB (`root@10.11.99.1`). The password is in the tablet settings under "GPLv3 Compliance".

**Host (macOS or Linux)**

- Go (the bridge module declares `go 1.27`).
- herdr-core. The bridge runs `~/.local/bin/herdr-core connect` by default; `-hc` sets another path.
- The `claude` CLI, logged in. The bridge looks for `claude` in `PATH`, then in `~/.local/bin/claude`. No API key is necessary.
- [uv](https://docs.astral.sh/uv/). `build.sh` runs `uvx --from pyside6-essentials==6.12.1 pyside6-rcc` to pack the QML.
- `ssh`, `scp` and `python3` (for the tools).

## Install

1. Build the bridge and start it once. The first start creates the token file `~/.config/hc-bridge/token` (mode 0600).

   ```sh
   cd bridge
   go build -o hc-bridge .
   ./hc-bridge
   ```

2. Connect the tablet with USB. Build and install the app. `deploy.sh` runs `build.sh`, copies the app to `/home/root/xovi/exthome/appload/hc-dash`, and copies the token to `/home/root/.config/hc-dash/token`.

   ```sh
   apps/hc-dash/deploy.sh
   ```

   - `RM_HOST` sets another ssh target (default `root@10.11.99.1`).
   - `HC_BRIDGE_ADDR=<mac-tailnet-ip>:8765` also writes `bridge.conf` for the Tailscale route. `HC_BRIDGE_SOCKS` sets the SOCKS5 address (default `127.0.0.1:1055`).

3. Keep the bridge running (step 1). In a second terminal, start the reverse tunnel. It reconnects by itself.

   ```sh
   bridge/tunnel.sh
   ```

4. On the tablet, start xovi (triple-press the power button with tripletap, or start it over SSH). Open AppLoad and tap **Agent Dashboard**.

### Optional: Tailscale

The RM2 kernel has no `/dev/net/tun`, so Tailscale runs in userspace mode on the tablet.

1. Install it over USB. Run the script again after each OS update.

   ```sh
   tools/install-tailscale.sh
   ```

2. Log in on the tablet, and open the URL that it prints:

   ```sh
   ssh root@10.11.99.1 /home/root/tailscale/tailscale up --hostname=remarkable --shields-up
   ```

3. Start the bridge with the tailnet listener. `-allow-peer` is mandatory and accepts only Tailscale addresses.

   ```sh
   bridge/hc-bridge -listen-tailnet <mac-tailnet-ip>:8765 -allow-peer <tablet-tailnet-ip>
   ```

4. Write `bridge.conf` on the tablet: `HC_BRIDGE_ADDR=<mac-tailnet-ip>:8765 apps/hc-dash/deploy.sh`.

Details and the design record are in [docs/TAILSCALE.md](docs/TAILSCALE.md).

### Optional: run the bridge as a service (macOS)

`bridge/hc-bridge.plist` is a LaunchAgent template. It starts the bridge at login and again after a crash.

```sh
cd bridge && go build -o ~/.local/bin/hc-bridge .
sed "s|__HOME__|$HOME|g" hc-bridge.plist > ~/Library/LaunchAgents/local.hc-bridge.plist
# replace __MAC_TAILNET_IP__ and __TABLET_TAILNET_IP__, or delete the two -listen-tailnet/-allow-peer pairs for USB only
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/local.hc-bridge.plist
```

Logs go to `~/Library/Logs/hc-bridge.log`. After a rebuild, run `launchctl kickstart -k gui/$(id -u)/local.hc-bridge`.

### Bridge flags

| flag | default | meaning |
|---|---|---|
| `-hc` | `~/.local/bin/herdr-core` | herdr-core binary |
| `-listen` | `127.0.0.1:8765` | TCP listen address (loopback only) |
| `-listen-tailnet` | | extra listen address on the tailnet (needs `-allow-peer`) |
| `-allow-peer` | | comma-separated peer IPs allowed on `-listen-tailnet` |
| `-token-file` | `~/.config/hc-bridge/token` | token file |
| `-screen-interval` | `2s` | `terminal.read` poll interval for an open page |
| `-demo` | off | fake sessions and screens; herdr-core is not used |
| `-transcribe-cmd` | built-in `claude -p` | executable that gets the ink PNG path as `argv[1]` and prints the text |

## Usage

- **Dashboard:** cards are grouped as Needs you, Running and Idle. The header shows the link state (`ONLINE · USB` or `ONLINE · TAILSCALE`) and the Tailscale state.
- **Session page:** tap a card. The page shows the last lines of the terminal and refreshes while it is open.
- **Prompt:** write on the pad. After a 4 s pause the host transcribes the ink. Read the transcript, then tap **Send**. A scribble gives "no readable text" and no **Send** button.
- **Drawing:** tap **Text** above the pad to change it to **Drawing**. Draw, then tap **Prepare**. The host puts the PNG beside the session's terminal, and the page shows the line to paste (`Look at this hand-drawn sketch: <path>`). Tap **Send drawing** to paste it.

  <p align="center"><img src="docs/img/screens/drawing-ready.png" width="45%" alt="A sketch ready to send, with the exact line that Send drawing pastes"></p>

  <sub>Drawing mode after **Prepare** (names and paths redacted). In a live test, Claude Code opened the pasted PNG with its Read tool and described the sketch, with no permission prompt.</sub>
- **Keys:** tap **Keys** to show the quick keys. Ctrl+C needs a second tap within 2 s.
- **Hide pad:** tap **Hide pad** to give the terminal the full height. Tap **Write** to show the pad again.
- **Rotate:** tap **Rotate** on the dashboard for landscape. In landscape the session page opens with the pad hidden, so the terminal gets the full width; **Write** opens the pad as a strip at the bottom.

<p align="center">
  <img src="docs/img/screens/dashboard-landscape.png" width="49%" alt="Dashboard in landscape">
  <img src="docs/img/screens/session-landscape.png" width="49%" alt="Session page in landscape with the pad open">
</p>

## Security model

- The bridge listens on `127.0.0.1` only. `-listen` refuses other addresses.
- The tablet must send the token in its first line. The bridge does not start if other users can read the token file.
- The tailnet listener is optional. It accepts only peers in `-allow-peer`, and the token is still necessary. The backend does not send the token over a non-loopback address without the SOCKS5 proxy of `tailscaled`.
- Nothing writes to a terminal without a tap. Only `send` (a tap on **Send**) and `key` (a tap on a key button) write.
- Send guard: the bridge accepts a `send` only if its text is exactly the transcript that this client got for that `id` and session, and only once.
- Keys allowlist: the bridge accepts only Esc, Enter, Up, Down, Tab, Shift+Tab, 1, 2, 3 and Ctrl+C, and only for the session that the tablet has open.
- Transcripts with control characters, format characters (for example ESC or U+202E) or bad UTF-8 are refused.
- The PNG of a handwritten prompt stays on the host and is deleted after use.
- The PNG of a drawing goes to the session's machine through herdr-core `terminal.put`, when you tap **Prepare**. This is the one write before **Send**: one file in the terminal's own put folder, which herdr-core removes with the terminal. It types nothing; only **Send drawing** pastes the path.

## Development loop

The UI hot-reloads, so you do not need to restart xochitl (each restart asks for the passcode).

- `apps/hc-dash/push-ui.sh` copies `ui/Dash.qml` to the tablet. The backend sees the new mtime and the shell reloads it in about 0.3 s.
- `tools/rm-screenshot.sh [out.png]` reads the screen from xochitl memory and writes a PNG (default `/tmp/rm-screen.png`).
- `tools/rm-tap.py X Y [X2 Y2]` injects a pen tap, or a swipe, at screen pixels (1404x1872).
- Tests: `go test ./...` in `bridge/` and in `apps/hc-dash/backend/`.
- All tools accept `RM_HOST` to set the ssh target.

A change to the backend needs `deploy.sh`. A backend that already runs keeps the old binary until it ends; `deploy.sh` prints what to do.

## Known limitations

- **OS 3.28 and later are not tested.** AppLoad 0.5.3 crash-loops xochitl on 3.28+, and AppLoad 0.6.0 fails on 3.27 and earlier. Turn off auto-update.
- **QML cache:** xochitl caches QML by URL until it restarts. `main.qml` adds a per-run stamp to the URL, but a stale `Dash.qml` can still show until the reload counter passes the old values.
- **Tailscale works in userspace mode only**, because the RM2 kernel has no `/dev/net/tun`. Wi-Fi stops while the tablet sleeps; the backend reconnects with a backoff.
- **E-ink latency:** a pen stroke shows in about 36–124 ms in QML, plus the e-ink refresh. Terminal redraws wait until 1.5 s after the pen lifts, because a relayout blocks the GUI thread.
- **Tethered start:** after a reboot the tablet runs stock. Start xovi again before you open the app.
- **Drawings:** the agent must be able to read a PNG path. In tests Claude Code read the file with no prompt; if your permission settings ask for Read permission, answer with the quick keys. A remote machine needs a herdr-core version with `terminal.put`; otherwise the page shows "cannot take files: run hc machine update".
- AppLoad drops records larger than about 180 KB, so the ink of one prompt is limited to 150 KB.
- Do not end the backend while the dashboard is open, and do not hot-reload the UI while a new backend starts. Both crashed xochitl in tests. Tap **Close app** before `deploy.sh`.
- A crash of xochitl ends on the passcode screen, which sleeps after about 1 min and stops Wi-Fi.

## Disclaimer

This is an unofficial hobby project. It is not affiliated with, endorsed by, or supported by reMarkable AS or Anthropic. "reMarkable" and "Claude" are trademarks of their owners. Modifying your tablet with xovi and AppLoad is at your own risk and can require a recovery. Read [docs/FINDINGS.md](docs/FINDINGS.md) ("Key blockers and risks") before you install.

## License

[MIT](LICENSE). The bundled font `apps/hc-dash/fonts/DejaVuSansMono.ttf` is under the DejaVu Fonts license ([apps/hc-dash/fonts/LICENSE](apps/hc-dash/fonts/LICENSE)).
