# reMarkable 2: live agent-session dashboard, feasibility study

Research only, no device access. Checked 2026-12-14.
Method: 5 parallel researchers, each followed by an adversarial fact-checker that opened the cited sources. Confidence: **V** = verified at source, **L** = likely, **A** = assumption.

## Device-specific plan (probed 2026-12-14)

**Device:** reMarkable 2 (`/etc/hwrevision` = `reMarkable2 1.0`).
- OS: `IMG_VERSION 3.27.3.0`. Kernel: 5.4.70-v1.6.3. Qt: 6.8.2.
- Storage: the root partition has 19 MB free. `/home` has 6.2 GB free.
- No xovi and no vellum.
- `/dev/uinput` is present. `/dev/net/tun` is absent.
- Input devices: pen `event1` ("Wacom I2C Digitizer"), touch `event2` (`pt_mt`), power key `event0`.

**Firmware decision: stay on 3.27.3.0.**
- Vellum's armv7 index has `appload 0.5.3-r3` for `remarkable-os >=3.26 <3.28` ([APKINDEX](https://packages.vellum.delivery/armv7/APKINDEX.tar.gz)).
- The RM2 3.27.3 crash in [#68](https://github.com/asivery/rm-appload/issues/68) stopped after a hashtab rebuild.
- An update to 3.29 brings no input benefit. The input-shim fixes were closed without a merge ([PR #89](https://github.com/asivery/rm-appload/pull/89)), and this design reads the pen from evdev.
- ☠️ An update to 3.29 is hard to undo. Rollback is unproven, because xochitl can migrate the documents. AppLoad 0.5.3 crash-loops on 3.28+ ([#87](https://github.com/asivery/rm-appload/issues/87)).
- The research did not agree on this point. The firmware researcher preferred an update to 3.29, because maintainers support only the latest xochitl. The install researcher and the architect chose to stay. Update only if 3.27 blocks a milestone.

**Architecture**
- **Device: one AppLoad app, `hc-dash`.**
  - QML front end: a dashboard of session nodes and a session page.
  - Reply text in DisplayMethodArea Content (3). Ink as UFast (0) Rectangle segments, as in [ink-sudoku](https://github.com/omnimaxxing/ink-sudoku).
  - Avoid QtQuick.Shapes, which renders blank, and `grabToImage`, which crashes xochitl.
  - Call `close()` only. `terminate()` crashed xochitl and rebooted the tablet ([notes](https://github.com/aslafy-z/remarkable-apps/blob/main/docs/skills/remarkable-appload-backend-app.md)).
- **Device: Go backend.** Build it static with `CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7`.
  - Use raw `SOCK_SEQPACKET` syscalls to talk to AppLoad. `net.Dial("unixpacket")` reads an empty record as EOF.
  - Read `/dev/input/event1` without a grab. Decode the 16-byte armv7 `input_event`, and add a focus gate.
- **Mac: `hc-bridge`.** It wraps `hc connect` (herdr-core 0.1.23):
  - `events.subscribe` (snapshot, then events, 15 s heartbeat, resnapshot after `missed`) for the nodes;
  - `terminal.read` for the session screen;
  - `terminal.send` for prompts. `terminal.send` waits up to 60 s while a person types in that terminal.
  - The bridge transcribes the handwriting PNG (1024 px or less) with Claude vision. The API key stays on the Mac.
  - Prior art for this flow: [croquis](https://github.com/aslafy-z/remarkable-apps/blob/main/apps/croquis/README.md) and [riddle](https://github.com/MaximeRivest/riddle).
- **Transport:** `ssh -N -R 8765:127.0.0.1:8765 root@10.11.99.1`. A test on this tablet proved the reverse tunnel. The backend dials `127.0.0.1:8765` with a token. Later the same tunnel runs over Wi-Fi (`rm-ssh-over-wlan on`), or over Tailscale in userspace mode (vellum `tailscale` 1.104.5 armv7; kernel TUN is never available on the RM2).
- **Safety:** nothing goes to an agent until the user taps **Send** on the transcript that the page shows.

**Latency evidence:**
- On RM2 firmware 3.24, with injected pen events, stroke lag was 95–101 ms with qtfb and 292 ms with a QML Canvas. The e-ink waveform time is not included ([atelier](https://github.com/aslafy-z/remarkable-apps/blob/main/apps/atelier/README.md)).
- Nobody has measured lag on 3.27.3 with a real pen. The handwriting milestone (M3) starts with that spike.

**Milestones** (each has an acceptance test)
- **M0: install and hello app.**
  - Steps: Wi-Fi joined, auto-update off, Auto sleep off. Back up `~/.local/share/remarkable/xochitl`. Run vellum bootstrap (check the sha256 `ae062f89…`). Run `vellum add xovi xovi-extensions qt-resource-rebuilder appload tripletap` (no launcherctl: it conflicts with tripletap). Run `ssh -t … xovi/rebuild_hashtable`. Run `xovi/start` with a second SSH session open.
  - Test: the hello app makes a backend echo round trip. After a reboot the tablet is stock, and a triple-tap brings AppLoad back.
- **M1: live dashboard.** Test: when an hc session starts or stops, its node changes in 5 s or less. If the tunnel drops, the tablet shows "offline", then resyncs when the tunnel comes back.
- **M2: read-only session page.** Test: agent output shows in 2 s or less, and the text stays readable.
- **M3: handwritten prompt.** First measure the pen lag. Then add a commit after an idle time (start at 2.8 s), transcription on the Mac, and confirm-to-send. Test: at least 9 of 10 prompts transcribe correctly.
- **M4: polish.** Add the Wi-Fi path, sleep and reconnect handling, and a battery measurement. Test: the app runs for 2 h with no xochitl restart.

**Install risks**
- `rebuild_hashtable` is interactive and needs a TTY. If the tablet has a passcode, someone must unlock the screen during the rebuild.
- A missing hashtab crash-loops xochitl. After 4 restarts in 10 min, the tablet can reboot. To recover, run `xovi/stock` or reboot.
- `bootstrap.sh --offline` does not install packages. Without Wi-Fi, use the manual scp method instead.

**M0 result (2026-12-14, on this device)**
- Installed offline, with scp, because the tablet has no Wi-Fi: xovi-extensions v19-23052026 (arm32) and AppLoad v0.5.3 (arm32). The hashtab was rebuilt for 3.27.3.0, and tripletap v1.1.1 is enabled.
- xochitl runs with xovi and AppLoad hooks, with 0 restarts.
- **Pen taps reach a QML `MouseArea`.** The test logged 10 taps across 2 openings of the hello app (`apps/hc-dash`). The question about pen input to QML is closed.
- `close()` returns to xochitl. AppLoad logs a harmless `window.qml:595 … 'unloading' of null` on unload.
- Still to do: a reboot with triple-tap to test the tethered start, the backend echo test, and vellum (needs Wi-Fi).

**M1 result (2026-12-14, verified by screenshots on the device)**
- The live dashboard and the read-only session page work end to end:
  - `bridge/hc-bridge` (Mac, on herdr-core) → `ssh -R` tunnel (`bridge/tunnel.sh`) → Go backend → QML.
  - It shows 13 real sessions from the Mac and a second machine. Status and turn updates arrive live.
- Terminal rendering:
  - The bundled DejaVu Sans Mono covers Claude Code's symbols. `※ ⏵ ⏺ ⏱ ⎿ ⏸ ⏹` map to ASCII.
  - Box-drawing runs shrink to fit one line.
  - The bridge joins lines that the program wrapped at the terminal width (`unwrap`, which uses `terminal.get` cols).
  - Scrolling snaps to whole lines.
- **Dev loop without restarts or the passcode:**
  - `apps/hc-dash/push-ui.sh` copies `ui/Dash.qml`. The backend sees the new mtime and makes the shell reload it, in about 0.3 s.
  - `tools/rm-tap.py X Y` injects a pen tap into `/dev/input/event1`.
  - `tools/rm-screenshot.sh` reads the BGRA frame from xochitl memory. It finds the anonymous mapping of 1404×1872×4 + header, because the old fixed offset after `/dev/fb0` broke after a restart.
- Each xochitl restart shows the passcode screen. Only the user can unlock it, so avoid restarts: use the hot reload.
- The RM2 cannot join a Wi-Fi network that is WPA3-SAE only. Use WPA2/WPA3 transition mode, or a WPA2 network.

**M3 result (2026-12-14, tested on the device with the user's own pen)**
- The user wrote "ip addr" on the pad. The Mac transcribed it in about 5 s with `claude -p --model sonnet`, so no API key is needed. The user tapped Send, `terminal.send` delivered it to a test terminal (`hcdash-echo`), and the page showed the echo live.
- Pen to first ink segment in QML: 36–124 ms (median about 57 ms). This number does not include the e-ink refresh.
- Fixes from the live test:
  - Auto-transcribe starts after a 4 s pause (2.5 s cut sentences). A new stroke during "Transcribing…" stops it.
  - Send moved to the right edge, away from Clear.
  - Scribbles give "no readable text" and no Send button.
- Safety: only a tap on Send writes to a terminal. The bridge accepts only the exact transcript for that id and addr, and only once.
- Dev trap: xochitl caches QML by URL until it restarts. `main.qml` now adds a per-run stamp to the URL, but this takes effect only after the next xochitl restart. Until then, touch `Dash.qml` until the reload counter passes the old values.

**Performance (2026-12-14, OS 3.27.3, 2× Cortex-A7 at 792 MHz, 1 GB RAM)**
- Load average 0.15–0.18. Free memory about 650 MB, no swap.
- xochitl: 153 MB RSS. Backend: 3 MB RSS, 6 threads, about 0.1% CPU.
- Temperature 22–29 °C. Root partition 18.7 MB free (92% used); `/home` 6.1 GB free.
- Session page with the pen stream and a 2 s screen poll, 30 s sample: all CPUs 6% busy, xochitl 3.4%, backend 1.9% (it reads the digitizer, hover included). xochitl 171 MB RSS, backend 3.8 MB. Load 0.71, 24 °C.

**Pen input (2026-12-14)**
- xochitl delivers the pen to QML as a Mouse device ("core pointer") and touch as TouchScreen ("pt_mt"). It also turns palm touches into mouse events, so no QML filter can stop palm ink.
- Fix: the backend reads `/dev/input/event1` (Wacom only) and streams pen points to the UI. Pen-down is sent at once, moves every 12 ms. The pad draws only from this stream. Mapping: `x = rawY*1404/15725`, `y = (20966-rawX)*1872/20966`.
- The digitizer reports 540 Hz. QML got 450–500 moves/s through the mouse path.
- Terminal redraws wait until 1.5 s after the pen lifts, because a relayout blocks the GUI thread.

**Quick keys and hidden pad**
- **Keys** shows Esc, Enter, ▲, ▼, Tab, ⇧Tab, 1, 2, 3, ^C. `^C` needs a second tap within 2 s. The bridge allows only these keys, and only for the open session (`terminal.keys`).
- **Hide pad** leaves only the pad's title row, so the terminal gets the full height.

## Verdict (general research, before the device probe)

**Feasible.** Use one **AppLoad app on xovi** with two parts:
- a QML or qtfb front end inside xochitl;
- a native backend that keeps a WebSocket open to a bridge on the Mac in front of herdr-core.

Do not build on Ghostwriter-style injection into native xochitl notebooks. Reuse only Ghostwriter's ideas and its coordinate code.

| Path | Verdict | Why |
|---|---|---|
| **A. AppLoad app (QML + backend, or qtfb "external" app) via xovi** | **Recommended** | Runs on current RM2 firmware (3.28–3.29). Tappable UI, network in the backend, per-region refresh modes. Still under active maintenance. |
| B. Standalone framebuffer daemon (rm2fb + /dev/input) | Fallback only | timower rm2fb is stable only up to 3.23 (3.28 is beta). ddvk rm2fb has had no release since 2024-01. Its own README sends users to Oxide or qtfb. |
| C. Ghostwriter-style (screenshot xochitl + inject pen/keys into notebooks) | Not for the dashboard | Screen capture is broken on RM2 3.24+. xochitl has no page-switch API. Injected and real strokes mix in the same evdev node. |

## Q1: Can an AppLoad app render a multi-node dashboard and switch pages on a pen tap?

**Yes, with one unverified detail.**
- An app is a directory: `manifest.json`, `icon.png`, `resources.rcc` (QML) and an optional `backend/entry` binary in any language. AppLoad starts the backend with `argv[1]` = a Unix socket. Each packet is `{int type; int len}` + a payload of up to 10 MiB. The backend can keep running in the background. **V**: [rm-appload README](https://github.com/asivery/rm-appload/blob/master/README.MD), [protocol.h](https://github.com/asivery/rm-appload/blob/master/src/protocol.h).
- The example RM2 backend build uses `cargo --target armv7-unknown-linux-gnueabihf`. **V**: [build-rm.sh](https://github.com/asivery/rm-appload/blob/master/examples/appload/full/build-rm.sh).
- **External (qtfb) apps:** the app gets a shared framebuffer (1404x1872), sends `UPDATE_PARTIAL` rects, and picks a refresh mode (`UFAST/FAST/ANIMATE/CONTENT/UI`) or a full refresh. It gets pen press/move/release events with pressure 0–100, plus touch, button, keyboard and rotation events. **V**: [qtfb common.h](https://github.com/asivery/rm-appload/blob/master/src/qtfb/common.h), [FBController.cpp](https://github.com/asivery/rm-appload/blob/master/src/qtfb/FBController.cpp).
- **Native QML apps:** `DisplayMethodArea` sets the waveform for each region through xochitl's internal type. **L**: [appload.qmd](https://github.com/asivery/rm-appload/blob/master/xovi/template/appload.qmd). The source does not show that a plain QML `MouseArea` gets pen taps, but it is likely. **L**.
- Prior art for network dashboards: TRMNL (HTTP dashboard, used daily on RM2 OS 3.27.3 with an older AppLoad), reTaskable (Rust CalDAV backend, armv7) and PitWall (live stream, tested only on a Paper Pro). **V**: [trmnl-remarkable](https://github.com/usetrmnl/trmnl-remarkable), [reTaskable](https://github.com/jdkruzr/reTaskable), [PitWall](https://github.com/sijokun/PitWall).
- **Design consequence:** draw nodes as QML items, or as qtfb rects. A tap sets the active session, and the app swaps to that session's view. Keep all network I/O in the backend: QtWebSockets in device QML is unverified.

## Q2: Does the RM2 support xovi/AppLoad on current firmware? What does root look like?

**Yes. You need no flash and no developer mode.**
- **Firmware:** 3.29 (October 2026) is the latest version on the [official release notes](https://support.remarkable.com/articles/Knowledge/Release-notes-overview). 3.30 exists at least for the Paper Pro ([ghostwriter PR #27](https://github.com/awwaiid/ghostwriter/pull/27)). **L**.
- **AppLoad v0.6.0** (2026-09-19) ships `appload-arm32` (the RM1/RM2 build). Vellum pins it to `remarkable-os >=3.28 <3.30`. **V**: [releases](https://github.com/asivery/rm-appload/releases), [vellum VELBUILD](https://github.com/vellum-dev/vellum/blob/main/packages/appload/VELBUILD).
- There is a first-hand RM2 report: a qtfb app runs through AppLoad on **RM2 OS 3.29.2.1**, Dec 2026. **V**: [rm-appload #90](https://github.com/asivery/rm-appload/issues/90).
- **Strict version match:** v0.6.0 fails silently on ≤3.27, and v0.5.3 crash-loops xochitl on 3.28+. Upstream supports only the latest public xochitl. **V**: [#87](https://github.com/asivery/rm-appload/issues/87).
- **Install:** run `vellum add xovi` (Alpine apk based, supports rm2), or use reManager. Both pick the build that matches the OS. **V**: [vellum](https://github.com/vellum-dev/vellum), [rm-xovi-extensions](https://github.com/asivery/rm-xovi-extensions).
- **Tethered:** after a reboot the tablet runs stock. Start xovi with xovi-tripletap (triple press of the power button) or over SSH. Do **not** auto-start xovi from systemd: on an encrypted tablet it bootloops the device. **V**: [rm-xovi-extensions](https://github.com/asivery/rm-xovi-extensions), [xovi-tripletap](https://github.com/rmitchellscott/xovi-tripletap).
- xovi arm32 is "still being tested", so the RM2 gets less testing than the Paper Pro. **V**: [xovi](https://github.com/asivery/xovi).
- **Toltec:** do not use it. It is archived and supports only 2.6.1.71–3.3.2.1666. On a newer OS it soft-bricks the device (blank screen). **V**: [toltec-dev.org](https://toltec-dev.org/), [remarkable.guide FAQ](https://remarkable.guide/faqs.html).
- **Root on RM2:**
  - SSH as `root` is built in. The password is under "GPLv3 Compliance". On OS <3.9 and >3.18 it is in Settings > Help > Copyrights and licenses. On 3.9–3.18 it is in Settings > About.
  - Over USB, run `ssh root@10.11.99.1`.
  - On OS >3.20, Wi-Fi SSH stays off until you run `rm-ssh-over-wlan on` once over USB. The setting is kept across updates.
  - ⚠️ `rm-ssh-over-wlan on` opens root SSH with a password to everyone on the Wi-Fi network. hc-dash does not need it: use USB or Tailscale.
  - The host key changes on each OS update.
  - **V**: [remarkable.guide SSH](https://remarkable.guide/guide/access/ssh.html).
- Developer mode is "not relevant for … reMarkable 1 and 2". **V**: [developer.remarkable.com](https://developer.remarkable.com/documentation/developer-mode).
- **Is the raw daemon the only path?** No. It is still possible (see Q3), but its framebuffer layer is the weak link on current firmware.

## Q3: Pen coordinates to screen pixels, and real-time e-ink updates

- **Screen:** 1404x1872 portrait, 226 DPI.
- **Input devices:**
  - Pen: `/dev/input/event1` ("Wacom I2C Digitizer"). `ABS_X` 0..20966, `ABS_Y` 0..15725, `ABS_PRESSURE` 0..4095, plus `ABS_DISTANCE` and tilt.
  - Touch: `event2` (multitouch). Buttons: `event0`.
  - **V**: [libremarkable dimensions.rs](https://github.com/canselcik/libremarkable/blob/master/src/dimensions.rs), [remarkable_mouse](https://github.com/Evidlo/remarkable_mouse/blob/master/remarkable_mouse/common.py).
- **Rotation:** the digitizer is turned 270° from the portrait screen, with no invert (libremarkable `Rot270`). **V**: [libremarkable device/mod.rs](https://github.com/canselcik/libremarkable/blob/master/src/device/mod.rs).
  ```
  screen_x = ABS_Y * 1404 / 15725
  screen_y = (20966 - ABS_X) * 1872 / 20966
  ```
  This is the inverse of Ghostwriter's tested transform: page (0,0) → raw (20966,0). **V**: [ghostwriter pen.rs](https://github.com/awwaiid/ghostwriter/blob/main/src/pen.rs).
- **Touch:** Gen2 is `Rot180 + invert_x`. Check it with `evtest` on the device.
- **Device detection:** find devices by capability (`BTN_STYLUS`+`EV_ABS` for the pen, `ABS_MT_SLOT` for touch), not by event number. **V**: [libremarkable scan.rs](https://github.com/canselcik/libremarkable/blob/master/src/input/scan.rs).
- **Tap detection:** a tap is `BTN_TOUCH` 1→0 with small travel. Use `BTN_TOOL_PEN` / `BTN_TOOL_RUBBER` to tell the tool. **A** (design choice).
- **Inside AppLoad you do not need any of this:** qtfb already gives pen events in framebuffer pixels and handles rotation (`quadToQuad`). **V**: [FBController.cpp](https://github.com/asivery/rm-appload/blob/master/src/qtfb/FBController.cpp). Known gaps: no hover, no eraser split, and the input shim drops rotation packets. **V**: [#94](https://github.com/asivery/rm-appload/issues/94), [#91](https://github.com/asivery/rm-appload/issues/91).
- **Rendering:** the RM2 has no EPDC. xochitl drives the panel through software (SWTCON).
  - In AppLoad, xochitl does the refresh, and the app selects a mode for each region.
  - For a raw daemon you need rm2fb: timower is stable to 3.23 (3.28 beta, swtcon mode); ddvk is stale. **V**: [rM2-stuff](https://github.com/timower/rM2-stuff), [ddvk rm2fb](https://github.com/ddvk/remarkable2-framebuffer).
- **Latency:**
  - Measured on RM2 OS 3.26 by direct SWTCON driving: GC16 updates of 1–10 phases take about 330–445 ms (fixed overhead + ~12 ms per phase). A2 is **not** a fast mode on this panel. Glf (10 phases) is best for strokes. **V**: [yobert/swtcon](https://github.com/yobert/swtcon).
  - The 21 ms stock figure is xochitl's own pen path, which a custom app does not get.
  - Expected UX: ~100–300 ms for small partial updates in UFAST/FAST, plus an occasional full GC16 to clear ghosting. **A**: nobody has measured this for qtfb on the RM2.

## Q4: Can Ghostwriter be generalized? How does the device connect to the Mac?

- **How Ghostwriter works:**
  - Capture: it reads xochitl's framebuffer from `/proc/<pid>/mem`, at the mapping after `/dev/fb0` plus an offset of 2629632 on 3.24+.
  - Trigger: a **finger** touch in a corner.
  - Output: pen strokes written into the real `/dev/input/event1` with evdev `send_events` (not uinput). Typed text goes through a uinput "Virtual Keyboard" into the text field that has focus (typed text exists on RM2 since OS 3.0).
  - LLM calls run **on the device**, with API keys on the device.
  - **V**: [screenshot.rs](https://github.com/awwaiid/ghostwriter/blob/main/src/screenshot.rs), [touch.rs](https://github.com/awwaiid/ghostwriter/blob/main/src/touch.rs), [pen.rs](https://github.com/awwaiid/ghostwriter/blob/main/src/pen.rs), [keyboard.rs](https://github.com/awwaiid/ghostwriter/blob/main/src/keyboard.rs), [main.rs](https://github.com/awwaiid/ghostwriter/blob/main/src/main.rs).
- **Blockers to generalizing it as is:**
  1. RM2 screenshots are garbled on 3.24+ (reproduced on 3.28.0.172). The fix is in reSnap PR #27 and has not been ported. **V**: [ghostwriter #25](https://github.com/awwaiid/ghostwriter/issues/25), [#20](https://github.com/awwaiid/ghostwriter/issues/20).
  2. xochitl has no page or notebook switch API. Page changes need simulated swipes and taps, which break on UI changes. **L**.
  3. A pen tap on a "node" in a notebook leaves ink. Injected strokes share the evdev node with the real pen.
  4. Ink throughput is limited by xochitl: a 1024-event kernel buffer, ~2000 strokes/s. **V**: pen.rs.
- **What to reuse:**
  - the coordinate transform;
  - the stroke-batching logic;
  - the "render reply as SVG → strokes" idea.
  In the AppLoad design the app owns its canvas. It captures the pen from qtfb events directly (no screenshot hack) and draws replies as vector strokes or text into its own framebuffer.
- **How to read the handwriting:**
  - send the stroke vectors (or a PNG made from them) to the Mac, which does handwriting recognition and runs the LLM;
  - xochitl's own recognition (as reTaskable uses it) is an option, but it needs a reMarkable account and OS 3.27.x hooks.
- **Link to the Mac:**
  - USB: `10.11.99.1`, the most reliable.
  - LAN Wi-Fi: the simplest.
  - Tailscale: no `/dev/net/tun` on the stock kernel, so it runs in userspace mode. Inbound connections work via `tailscale up --ssh`. Outbound connections need a SOCKS proxy or `tailscale nc`. **V**: [remarkable.guide Tailscale](https://remarkable.guide/tech/tailscale.html), [gist](https://gist.github.com/cceckman/eafd57463f757d9488749a9ea87d808c).
  - A vellum armv7 tailscale 1.104.5 package is listed by one checker and was not found by another. **L**: [vellum packages](https://github.com/vellum-dev/vellum/tree/main/packages).
- **Proposed protocol:**
  - The device backend dials **out** to a Mac-side bridge in front of herdr-core, over a WebSocket.
  - Messages: `sessions.list/update` (id, title, state, last activity), `session.open`, `prompt.submit` (stroke vectors or a PNG), `reply.delta` (streamed text, or SVG paths for ink), `ack/resync`.
  - Keep LLM, OCR and secrets on the Mac. Reconnect on wake.

## Key blockers and risks

- ☠️ **Firmware updates:** an OTA update replaces the rootfs. AppLoad then needs a new release (3.28 support came about a week after the 3.28 OS), and each update needs `xovi/rebuild_hashtable`. A stale hashtab makes xochitl panic in a loop. Turn **off** auto-update. Update only after reManager or vellum show support. **V**: [#75](https://github.com/asivery/rm-appload/issues/75), [#68](https://github.com/asivery/rm-appload/issues/68).
- ☠️ **Bricking:**
  - Soft brick: Toltec on a current OS, or xovi auto-start on an encrypted device. You can recover a soft brick over USB SSH.
  - Hard brick: recovery needs a Linux host, a pogo-pin adapter and an SBU1/SBU2 short. A wrong pogo orientation can fry the device. **V**: [remarkable2-recovery](https://github.com/ddvk/remarkable2-recovery).
  - `codexctl` can roll back to the previously installed version, but not across 3.11.2.5. **V**: [codexctl](https://github.com/Jayy001/codexctl).
- **Tethered start:** after each reboot, run tripletap (or SSH) before the dashboard can load.
- **Wi-Fi and sleep:** suspend stops Wi-Fi and pauses the daemon. You need reconnect-on-wake. Keeping the device awake costs battery. **A** (not measured).
- **Input gaps in AppLoad:** no hover, no eraser split, pressure only 0–100, rotation packets dropped (#91, #94; fixes pending in PR #89). This is fine for taps and handwriting. Rich ink may need its own `/dev/input` reader.
- **Maturity on the RM2:** arm32 xovi is less tested. Only one first-hand report shows AppLoad 0.6.0 on RM2 3.29.2.1.

## Next steps

1. **Owner:** read the build with `cat /etc/version` (Settings > About also shows it). Turn off auto-update.
2. **Owner:** turn on root SSH over USB (password under GPLv3 Compliance). (Not needed for hc-dash; see the warning about `rm-ssh-over-wlan` above.)
3. **Agent:** install vellum, then `vellum add xovi appload tripletap`. Check that a stock example app loads.
4. **Agent (spike, about 1 day):**
   - build a hello-world AppLoad app with a Rust armv7 backend and a WebSocket client;
   - show 6 QML nodes and switch views on a pen tap;
   - measure the tap → redraw latency in UFAST and FAST.
5. **Agent:** write a Mac-side bridge (herdr-core adapter) for the session list and streamed replies. Test over USB first, then over LAN, then over Tailscale.
6. **Agent:** build the session page as a qtfb external app (pen capture → strokes to the Mac → OCR/LLM → replies drawn as text or SVG strokes).

## Sleep and the deploy crash (2026-12-15)

- Auto sleep is off (`IdleSuspendDelay=0` in xochitl.conf). The tablet stays awake while it shows the dashboard.
- The passcode screen ignores that setting: it sleeps after about 1 min, and Wi-Fi stops during sleep, so the tablet leaves the tailnet.
- A crash of xochitl always ends on the passcode screen. One crash came from a deploy that hot-reloaded Dash.qml while a new backend registered ("There are 2 controllers", then "We crashed").
- Safe deploy: tap "Close app" first, copy the files, then open the app again. Do not touch Dash.qml to pass the QML cache while a backend starts.
