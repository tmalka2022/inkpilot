# hc-dash protocol v1

Three hops:

```
QML (hc-dash UI) <-AppLoad socket-> Go backend (tablet) <-TCP 127.0.0.1:8765 via ssh -R-> hc-bridge (Mac) <-JSON-RPC stdio-> `herdr-core connect`
```

## Transport

- **Bridge <-> backend:** TCP. One JSON object per line (UTF-8, `\n`). The bridge listens on `127.0.0.1:8765` on the Mac. `-listen` accepts only a loopback address.
- **Tailnet listener (optional):** `-listen-tailnet <mac-tailnet-ip>:8765 -allow-peer <tablet-tailnet-ip>`. The bridge accepts these two flags only with Tailscale addresses (`100.64.0.0/10` or `fd7a:115c:a1e0::/48`), and it refuses each peer that is not in `-allow-peer`. If the listener fails (Tailscale is down), the bridge tries again every 5 s to 30 s. The loopback listener keeps working.
- **Tunnel:** `ssh -N -R 8765:127.0.0.1:8765 root@10.11.99.1` from the Mac (`bridge/tunnel.sh`). The tablet backend then dials `127.0.0.1:8765` on the tablet.
- **Backend <-> QML:** AppLoad messages. Type `1` carries one protocol JSON object as text. The backend forwards bridge objects to QML unchanged, and adds `link` objects.

## Auth

- The bridge reads the token from `~/.config/hc-bridge/token`. If the file is missing, the bridge creates it (32 random bytes, hex, mode 0600). The bridge does not start if group or other users can read or write the file.
- The tablet keeps a copy at `/home/root/.config/hc-dash/token` (mode 0600). The deploy script copies it there.
- The first line from the backend must be `hello` with the correct token. Otherwise the bridge closes the connection.

## Messages

Every object has a field `t` (type).

### Backend -> bridge

| t | fields | meaning |
|---|---|---|
| `hello` | `token`, `proto: 1` | First line. |
| `open` | `addr` | The user opened a session page. Send a `screen` now and refresh every `screen_interval_ms` while it is open. |
| `close` | | The page is closed. Stop `screen` refreshes. |
| `ping` | | Keepalive, every 15 s. |

### Bridge -> backend

| t | fields | meaning |
|---|---|---|
| `hello_ok` | `proto: 1`, `core` (name) | Auth accepted. A `core` message and a `sessions` message follow at once. |
| `core` | `up`, `msg` | The state of the link from the bridge to herdr-core. Sent after `hello_ok` and on each change. While `up` is `false`, the `sessions` data is old and `msg` gives the cause. |
| `sessions` | `items: [Session]`, `seq` | The full list of live sessions. Sent at the start and after each change, at most once per second. |
| `screen` | `addr`, `text`, `seq` | The last lines of a terminal (`terminal.read`, at most 60 lines, trailing blank lines removed). Sent only when the text changed, and one time after each screen `error`. |
| `error` | `msg`, optional `what`, `addr`, `id` | Something failed. The connection stays open. See "Errors". |
| `pong` | | Reply to `ping`. |

`Session`: `{addr, where, agent, status, kind, msg, turn, cwd, machine}`.
- `machine` is the part of `addr` before `/`, or `""` for this Mac.
- `status` is herdr-core `Status.state` (`idle`, `working`, `done`, `blocked`, `error`), or `""` when the program reports none.
- `kind` is herdr-core `Status.kind` when `status` is `blocked` (`permission`, `question` or `auth`; the bridge cuts another word at 24 characters). It is `""` in all other states, and when the program gave no kind.
- `msg` is herdr-core `Status.msg` as one line of at most 120 characters (a cut text ends in `…`), or `""`. The program writes this text, and it can change many times in a minute while an agent works.
- Shells (`agent` in `zsh`, `bash`, `sh`, `fish`, `nu`) are left out of the list.

### Errors

- `{t:"error", what:"screen", addr, msg}`: the bridge could not read the screen of the open page `addr`. It never has an `id`, and it is not about the write pad. The bridge sends it one time for each new error text. The next `screen` for that `addr` means that the error is gone.
- `{t:"error", addr, id, msg}`: the bridge refused an `ink` or a `send` with that `id`, or the transcription or drawing upload for that `id` failed.
- `{t:"error", msg}`: all other errors (bad JSON, unknown type).

### Backend -> QML only

| t | fields | meaning |
|---|---|---|
| `link` | `state`: `connecting` / `online` / `offline`, `msg` | The state of the link to the bridge. |

### QML -> backend

AppLoad type `1` with a JSON object: `open{addr}` or `close`. The backend passes it to the bridge.

## M3 additions: handwritten prompts

### UI -> backend -> bridge (the backend passes these through unchanged)

| t | fields | meaning |
|---|---|---|
| `ink` | `addr`, `id`, `w`, `h`, `strokes: [[x0,y0,x1,y1,...], ...]`, optional `mode` | Pen strokes from the write pad, in pad pixels (integers). `id` is a string that the UI picks for each prompt. `mode` is `"text"` (the default) or `"drawing"`. See "Drawings". |
| `send` | `addr`, `id`, `text` | The user tapped **Send** on the transcript shown. Only this message writes to a terminal. |

### Bridge -> backend -> UI

| t | fields | meaning |
|---|---|---|
| `transcript` | `addr`, `id`, `text`, optional `mode`, `path` | The handwriting as text. For a drawing, `mode` is `"drawing"` and `path` is where the PNG landed. |
| `sent` | `addr`, `id`, `ok`, `msg`, optional `retry`, `unknown` | The result of `terminal.send`. `msg` is plain text for the user, with no period at the end. See "Send results". |
| `busy` | `addr`, `id`, `what` (`transcribing`, `uploading` or `sending`) | Work started; the UI shows it. |

### Bridge behaviour

- `ink` with a `mode` other than `"text"`, `"drawing"` or none gets an `error` ("ink refused: unknown mode").
- `ink` and `send` are accepted only when `addr` is the session that this client has open (the last `open`). Otherwise the bridge sends an `error` with `addr` and `id` ("that session is not open").
- `ink`: render the strokes as a black-on-white PNG (3 px lines, 16 px margin, scaled down so the longest side is at most 1600 px). Run the transcribe command (`-transcribe-cmd`, default `claude -p --model sonnet --setting-sources "" --strict-mcp-config --disable-slash-commands --allowedTools Read --no-session-persistence <prompt>`, where the prompt names the PNG path) with a 60 s timeout. Send `transcript` with the trimmed output, or `error`.
- `send`: call `terminal.send` with `{terminal: addr, text}`. Send `sent`. The bridge refuses a `send` with empty text, and a `send` whose `id` never got a `transcript` from this bridge.
- Delete each PNG of a transcription after use. A drawing is never written to a file on the host (see "Drawings").
- `-transcribe-cmd` is the path of an executable that gets the PNG path as argv[1]. Without the flag, the bridge runs the built-in `claude -p` command.
- If the transcriber outputs `<<NO_TEXT>>`, the bridge sends `error` ("no readable text: write again") and no `transcript`.
- The bridge joins the transcript into one line. If the line has a control character, a format character (for example ESC, a zero-width character, U+202E) or bad UTF-8, the bridge sends `error` ("transcript has hidden characters: write again"). If the line is longer than 2000 characters, the bridge sends `error` too. Thus the text that the user sees is the text that `terminal.send` pastes.
- An `error` for `ink` or `send` carries `addr` and `id`, so the UI can match it to its prompt.
- Send guard: the same client got a `transcript` with this `id` and `addr`, and `text` is exactly that transcript. Each `id` can be sent once.
- A new `ink` from a client cancels that client's running transcription. The cancelled job sends nothing.

### Send results

| `sent` fields | meaning | the id |
|---|---|---|
| `ok: true` | herdr-core typed the text. `msg` is `turn N`. | used |
| `ok: false`, `retry: true` | herdr-core refused before it typed. The text did not reach the terminal. The UI keeps the transcript and keeps **Send** enabled. | free again |
| `ok: false`, `unknown: true` | The result is not known. The text possibly reached the terminal. The UI must not offer **Send** again for this transcript. | used |

- `retry` cases: herdr-core was not connected, or `terminal.send` gave the error kind `blocked` (the agent shows a dialog: answer it with the keys, then tap **Send** again), `status_mismatch`, `finished`, `not_found`, `machine_unknown` or `invalid_params`.
- `unknown` cases: no answer in 90 s, the connection to herdr-core closed during the call, the error kinds `unavailable`, `cancelled` and `config`, and each error that the bridge does not know.
- A failed `sent` always has `retry` or `unknown`.
- The bridge timeout for `terminal.send` is 90 s. The UI watchdog must be longer (100 s), so the answer of the bridge wins.

## Drawings

The user can send the ink as a picture, not as text. The agent gets one line of text with the path of a PNG.

UI -> bridge: `{t:"ink", addr, id, w, h, strokes, mode:"drawing"}`.

Bridge -> UI:

```
{t:"busy", addr, id, what:"uploading"}
{t:"transcript", addr, id, text:"Look at this hand-drawn sketch: /abs/…/sketch-<id>.png", mode:"drawing", path:"/abs/…/sketch-<id>.png"}
{t:"error", addr, id, msg}
```

Then `send` is the same as for handwriting: `{t:"send", addr, id, text}`, and the bridge replies `sent` with the same `retry` and `unknown` rules.

Bridge behaviour:

1. The bridge does the same checks as for `ink`: `addr` and `id` are present, and `addr` is the open page.
2. It renders the strokes as for handwriting, but with 4 px lines. It encodes the PNG in memory: no file on the host. A PNG larger than 2 MB gets an `error` ("draw less").
3. It calls `terminal.put{terminal: addr, name: "sketch-<id>.png", data: <base64>}` with a 30 s timeout. The name keeps only `[A-Za-z0-9-]` of `id`, at most 40 characters. herdr-core adds a suffix if the name is taken.
4. It builds the text `Look at this hand-drawn sketch: <path>`, where `<path>` is `PutResult.path`. The path must be absolute (`/…` or `X:\…`), at most 512 characters, and pass the transcript checks (no control or format characters, valid UTF-8).
5. It adds `id + addr + text` to the send ledger of the client, and sends `transcript` with `mode` and `path`.

Rules:

- **One write before Send.** `terminal.put` writes one PNG into the own put folder of the terminal on its machine, when the user taps **Prepare**. It types nothing, and the agent does not see the file until the path is pasted. herdr-core removes the folder with the terminal. Only `send` pastes the path.
- The UI never sends a drawing `ink` by itself: no 4 s timer, and no new `ink` after a link reset. Each put follows a tap on **Prepare**.
- The UI must send the exact `text` it showed. A `retry` frees the `id`, and the next `send` uses the same file and path; the bridge does not put again.
- A new `ink` cancels a running put. The cancelled job sends nothing. If herdr-core already stored the file, the file stays in the put folder of the terminal and is never pasted.
- A failed put adds nothing to the ledger, so a `send` for that `id` is refused.
- The bridge never uses `file.write` or `machine.exec` to move the file.

Put errors (`msg` of the `error`):

| cause | `msg` |
|---|---|
| kind `not_found`, `machine_unknown`, `finished`, `unavailable` | the same text as for other calls, for example "that session has ended" |
| kind `invalid_params` | "drawing upload refused by herdr-core" |
| kind `internal` | "herdr-core could not store the drawing" |
| JSON-RPC `-32601` (no such method), kind `needs_update`, `incompatible`, `unsupported_generation` | "that machine's herdr-core cannot take files: run hc machine update" |
| herdr-core not connected | "herdr-core is not connected: tap Prepare again later" |
| no answer in 30 s | "herdr-core did not store the drawing in 30 s" |
| other | "drawing upload failed: …" |

## Quick keys

| direction | t | fields | meaning |
|---|---|---|---|
| UI -> bridge | `key` | `addr`, `key` | Press one key in the open session through `terminal.keys`. |
| bridge -> UI | `keyed` | `addr`, `key`, `ok`, `msg` | The result. |

- Allowed keys: `esc`, `enter`, `up`, `down`, `tab`, `shift+tab`, `1`, `2`, `3`, `ctrl+c`. The bridge refuses any other key.
- `addr` must be the session that this client has open.
- The bridge presses one client's keys one at a time, in the order it got them. If 16 keys wait, it refuses the next key.
- The UI asks for a second tap within 2 s before it sends `ctrl+c`.

## Rules

- The backend reconnects with a backoff from 1 s up to 10 s, and sends `link` changes to QML.
- After a reconnect, the backend sends `open` again if a page is open.
- Only `send` and `key` write to a terminal. `send` needs a tap on **Send** on the transcript shown; `key` needs a tap on a key button.
- `terminal.put` for a drawing writes a file beside the terminal after a tap on **Prepare**, but it types nothing (see "Drawings").

## Demo mode

`hc-bridge -demo` serves invented sessions through the same protocol. The bridge does not start or call herdr-core. Use it for screenshots, UI work and demos without real data.

- The bridge shows 8 sessions on two invented machines, `laptop` and `build-box`. They cover all states: `blocked` with kind `permission` and `question`, `error`, `working`, `idle` and `done`.
- The states change slowly. A working session runs a fake task for about a minute, then it is `done`. A done or idle session starts a new task after 1 to 3 minutes. A dialog or an error clears after 1 to 4 minutes.
- Each session has an invented Claude Code screen (prompt box, tool calls, diff lines). The screen of a working session changes as the task runs.
- `hello_ok` has `core: "demo"`, and `core` is always `up: true`.
- `send` and `key` go through the same guards as in real mode (open page, send ledger, key allowlist, key queue). Then they change only the fake session:
  - `send` adds the text as a user turn and starts a short fake reply. While a dialog waits, `send` fails with `retry: true`, as `terminal.send` with the kind `blocked` does.
  - `enter`, `1` and `2` approve a permission dialog, `3` and `esc` refuse it, and `up` / `down` move the cursor. `1`, `2`, `3` and `enter` answer a question. `esc` and `ctrl+c` stop a working session. `shift+tab` changes the mode line.
- `ink` works as in real mode: the bridge runs the transcribe command on the Mac.
- `ink` with `mode:"drawing"`:
  - On `laptop` sessions, the fake put stores nothing on disk. It returns the path `/tmp/hc-demo/<t>/<name>`, for example `/tmp/hc-demo/t7/sketch-p1.png`. A `send` of that text adds the lines `● Read(<path>)` and `⎿  Read image (<n> KB)`, then a fake reply about the sketch.
  - On `build-box` sessions, the put fails as on a machine whose herdr-core has no `terminal.put`: "that machine's herdr-core cannot take files: run hc machine update".
