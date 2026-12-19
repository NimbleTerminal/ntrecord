# ntrecord live mode: a control plane for driving terminal programs

Date: 2026-12-19

Marked *(Evan)* = decided by Evan. *(my call)* = proposed by Claude, open to correction.

## Intent

Agents can build terminal apps, but they can't *use* one: their shell tools run a command and read
its output; they can't hold a live terminal, press keys, and look at the screen. ntgym (Evan's
private gym for agentic feedback loops on NimbleTerminal) wants a second kind of task: an agent uses an
existing NimbleTerminal app, such as jackspratslean, the Lean proof explorer, to accomplish something.
Its path is compared with a human's, and the gaps become UX, docs and help fixes to the app.

ntrecord already owns a program on a real PTY with a libghostty-vt screen, Kitty graphics included,
and records it. **Live mode** adds an optional control plane: a running ntrecord session that another
process drives and observes over a local socket, while everything is recorded. *(Evan: "add an
optional live control plane to ntrecord"; build it here first, gym-first.)*

## Goals

1. Start a program under ntrecord with a control socket; drive it (keys, text, paste, mouse, resize)
   and observe it (screen text, styled cells, cursor, title, alt-screen, Kitty placements, OSC 7501
   status and actions, PNG screenshots).
2. Wait for things to happen, with timeouts: text on screen or in a region, the screen staying
   unchanged for a while (no visible change, even if the program keeps writing), a program status,
   the program exiting.
3. Record everything, always: a `.cast` (output and input), a log of every control request and
   response, and periodic **keyframes** (self-contained screen snapshots).
4. Usable from any agent harness with only a shell: an `ntrecord ctl` client.
5. Export a session as a VHS `.tape` that replays it.
6. Record a **human** doing the same thing, producing the same artifacts, for comparison.

## Non-goals

- Network transports. A local Unix socket only. `sip`/WebSocket for booba-beanstalk comes later.
- A multi-session daemon: one session per `ntrecord live` process; run several for several sessions.
- An MCP server (an adapter can wrap `ctl` later), Windows, deterministic/virtual-clock mode.
- Resizing a running session: `render.Renderer` is fixed-size; resize needs new public `render`
  API. v1 sessions have a fixed size set at start. *(my call)*
- Self-daemonizing. Whoever starts `ntrecord live` (in ntgym, the gym's runner, before the agent
  starts) keeps it in the foreground; agents get only the socket. `--detach` can come later. *(my call)*
- booba's terminal-actions convention (JSON inside OSC 7501, unstable). v1 reports OSC 7501 program
  statuses only. *(my call)*
- Decoding a human's raw input into named keys (legacy, CSI-u, mouse). v1 records raw `"i"` bytes;
  the decoder, and exporting human sessions as tapes, are follow-ups. *(my call)*
- Moving booba-beanstalk off `vt10x`: a separate task, onto booba / ntwebterm. *(Evan)*

## Anti-goals

- **Mirroring the tape language.** The tape language stays VHS-compatible on purpose; the control
  protocol is new and more expressive and doesn't copy it. Tapes appear only as an export. *(Evan)*
- A second terminal engine, or a second recording path: live mode reuses `internal/record` and
  `render`.
- Opening the socket to anything but the user (no world-readable socket, no TCP).

## Constraints from the codebase

- `internal/record.Run` already serializes PTY output and tape controls through one FIFO (`event`,
  `control`), so a control can't overtake output already read. Live requests enter the same FIFO.
- Only `render` imports libghostty (cgo); a boundary test (`internal/boundaries`) enforces each
  package's imports. `render` is a **public library**: new methods are deliberate API.
- `render` already has `Key`, `TypeRune`, `Paste`, `Scroll`, `Text(scope)`, `ProgramStatuses`,
  `Frame`. Missing for live mode: styled cells, cursor position, window title, alt-screen flag,
  image placements, and mouse encoding.
- `asciicast` is a public package; the cast format already has input (`"i"`) events.
- `skills/ntrecord/SKILL.md` quotes CLI flags and error text verbatim and must be updated.
- The program's environment comes from `environment()` (`TERM=xterm-ghostty`, embedded terminfo).

## Approaches considered

Where the control plane lives *(Evan picked 1)*:

1. **ntrecord live mode (chosen):** local, one session, Ghostty screen and Kitty support already
   there, recording already there. Keyframes designed so booba-beanstalk can share them later.
2. **booba-beanstalk first:** already has rooms, a controller role, observers, keyframes and
   replay. But its server-side screen is `vt10x` (it predates a Go libghostty binding) and differs
   from its ghostty-web client; it needs that move first.
3. **A shared Ghostty-based keyframe package first**, then both. Right end state; too much at once.

Transport *(my call; Evan agreed to the sketch)*: newline-delimited JSON over a Unix socket, with a
`ctl` client. Rejected for v1: HTTP (more surface, nothing gained locally), MCP as the primary
interface (harness-specific; `ctl` works from any shell), gRPC (dependency weight).

## Design

### Commands

```
ntrecord live [flags] -- <program> [args...]
    --socket PATH        control socket (default: $XDG_RUNTIME_DIR/ntrecord/<id>.sock, else a
                         private temp dir); printed on start, and written to --info
    --info PATH          write {"socket":..., "pid":..., "dir":...} as JSON once ready
    --dir DIR            session directory for artifacts (default: ./ntrecord-live-<id>)
    --cols N --rows N --theme NAME --font-size N    as for `record`
    --keyframe-every D   periodic keyframes (default 10s; 0 disables periodic, on-demand still works)
    --interactive        also attach this terminal: a human drives, and the socket observes
    --exit-with-program  stop the server when the program exits (default: keep serving until stop)

ntrecord ctl [--socket PATH | --info PATH] <op> [args] [--json]
```

Several clients may connect. Each connection handles one request at a time, in order; requests
from different connections interleave in the session FIFO in arrival order. Any number of waits may
be pending at once (one per connection), each with its own deadline; input from one connection is
allowed while another connection waits. *(my call)*

`ctl` prints human-readable output by default and the raw response with `--json`; exit status is 0
on success, 1 on a failed request (with the error message), 2 on a bad invocation, and 3 when a wait
timed out. *(my call)*

### Protocol (`ntrecord.live/v1`)

One JSON object per line in each direction. Request `{"id": n, "op": "...", ...args}`; response
`{"id": n, "ok": true, "result": {...}}` or `{"id": n, "ok": false, "error": {"code": "...",
"message": "..."}}`. The first request on a connection may be `hello`, returning the protocol
version, session id, size and capabilities. Several clients may connect; requests are serialized
into the session FIFO in arrival order. *(my call)*

Every **visible** change bumps a **revision** (`rev`): cells (text or style), cursor position or
visibility, title, alt-screen, image placements, or program status. Output that changes nothing
visible (a spinner rewriting the same frame, a Bubble Tea tick) does not. After each batch of PTY
output the session compares a cheap hash of that state with the previous one. *(my call)*
The session keeps the screens of the last 256 revisions; `diff since` an older rev returns
`rev_expired` along with the full current screen. *(my call)*

| Op | Args | Result |
|---|---|---|
| `hello` | | version, session id, cols, rows, program, started |
| `screen` | `scope` (screen\|line\|scrollback), `region` {row,col,rows,cols}, `cells` (bool) | rev, lines (text), cursor {row,col,visible}, title, alt_screen, size; with `cells`, per-line style runs |
| `diff` | `since` rev | rev, changed line indexes with new text (and runs if `cells`) |
| `shot` | `path` (optional) | PNG of the current frame (with Kitty images); path written, or base64 |
| `images` | | Kitty placements: id, cell rect, pixel size, content hash |
| `status` | | OSC 7501 program statuses, and published actions (booba action bar) |
| `key` | `keys` [names or chords, e.g. "Down", "Ctrl+C", "Shift+Tab"], `repeat`, `interval` | rev after send |
| `type` | `text`, `interval` | rev after send |
| `paste` | `text` | bracketed paste when the program enabled it |
| `mouse` | `action` (click\|down\|up\|move\|scroll), `row`, `col`, `button`, `delta` | rev after send |
| `wait` | one of: `text` (regex) with `scope`/`region`; `stable` duration; `status` match; `exit`; plus `timeout` | rev and what matched; `timeout` error carries the last screen text |
| `keyframe` | | writes a keyframe now; returns its path and rev |
| `mark` | `note` | adds a labelled marker to the cast and log (task boundaries, human notes) |
| `events` | `since` rev, `follow` (bool) | stream: output-changed, title, bell, status, exit, keyframe |
| `export` | `format` (tape) , `path` | writes a VHS tape of the session |
| `stop` | `signal` (default HUP) | stops the program and finalizes artifacts |

Errors have stable codes (`timeout`, `exited`, `bad_request`, `unknown_key`, `rev_expired`,
`read_only`) and messages
written for the agent reading them, e.g. "wait timed out after 5s for /Goal/; last screen: ...".

### Waiting

`wait text` uses the existing `Wait` semantics (current state counts, including output that arrived
before the wait), with a scope or region. `wait stable` waits until `rev` hasn't changed for the given
duration: the screen stopped changing, even if the program keeps writing (the live analogue of
deterministic mode's settle), which lets an agent wait for "the app
finished redrawing" without knowing what will appear. `wait status` matches OSC 7501 like
`Wait+Status`. `wait exit` returns the exit status.

### Recording and artifacts (session directory)

```
<dir>/session.json     id, program, args, size, theme, start/end, exit status, ntrecord version
<dir>/session.cast     asciicast with output ("o"), input ("i"), resize ("r") and marker ("m") events
<dir>/control.jsonl    every request and response, with timestamps and the rev before and after
<dir>/keyframes/       NNNNNN.json (+ .ansi), periodic and on demand
<dir>/shots/           screenshots taken through `shot` without a path
```

The control log plus the cast is the **path**: what the agent (or the human) saw and did, in order.

### Keyframes *(designed for sharing with booba-beanstalk later)*

A keyframe is a self-contained, engine-neutral snapshot:

```json
{"v":1, "rev":812, "t":12.48, "cols":120, "rows":36, "cursor":{"row":3,"col":10,"visible":true},
 "title":"jackspratslean", "alt_screen":true,
 "lines":["...text..."],
 "runs":[[{"col":0,"len":12,"fg":"#e6e6e6","bg":null,"bold":true}]],
 "images":[{"id":7,"row":2,"col":40,"rows":12,"cols":30,"hash":"sha256:..."}],
 "status":[{"app":"jsl","id":"proof","state":"ok"}]}
```

Colors are stored as the program set them: `{"idx": 4}` for a palette color, `{"rgb": "#e6e6e6"}`
for a direct color, `null` for the default, so a viewer can apply its own theme. Image pixels are
stored once per content hash in `keyframes/images/<sha256>.png` and referenced by hash. *(my call)*

plus a `.ansi` redraw sequence that recreates the screen from scratch: text and style only in v1
(no Kitty image retransmission) (the same idea as
booba-beanstalk's `vterm.Snapshot`). The JSON is what agents and tools read; the `.ansi` is what a
terminal or a late-joining observer replays. Nothing in the format depends on Ghostty. *(my call)*

### Humans

`ntrecord live --interactive -- jackspratslean ...` attaches the user's terminal like `ntrecord
record`, and records input as `"i"` events, so a human session produces the same artifacts. The
session keeps its fixed `--cols/--rows` (as `record` does), so human and agent sessions compare;
`live` warns if the user's terminal is smaller. Socket clients can observe but input ops return
`read_only` (pairing a human and an agent is a follow-up). Human and agent paths are compared by
screens visited (keyframes, revs), time and `mark`ed task boundaries in v1, not keystroke by
keystroke. *(my call)*
`ctl mark "task 3 start"` (from another terminal, or a hotkey later) labels task boundaries. *(my
call: the hotkey can come later)*

### Tape export

`export` turns an agent session's control log into a VHS tape. A tape can only start a shell, so
the export starts the program with `Hide`, `Type "<program args, shell-quoted>"`, `Enter`, a
`Wait+Screen` for the first screen the session saw, then `Show`. `key`/`type`/`paste` become key
and `Type` commands. Instead of wall-clock `Sleep`s, each step is followed by a `Wait+Screen` for a
line of text that the recorded screen gained at that step, so replay is reliable at any speed.
`shot` becomes `Screenshot`. Anything with no tape equivalent (mouse, `wait stable`, `diff`) becomes
a comment. The test: replaying the export reaches the same screen text as the session's last
keyframe before `stop`. Human sessions aren't exported in v1. *(my call)*

### Code layout *(my call)*

- `internal/record`: factor the session core (PTY + renderer + FIFO + cast writer) out of `Run` into
  a `Session` that both tape mode and live mode drive. Tape behavior must not change (the VHS corpus
  and golden tests guard it).
- `internal/live` (new): socket server, protocol types, request handlers, control log, keyframes,
  tape export. Uses `render` and `internal/record`; no libghostty or `os/exec` of its own.
- `render` (public): add `Cells(region)` (style runs, colors as set), `Cursor()`, `Title()`,
  `AltScreen()`, `Placements()`, `Mouse(...)` encoding, and a cheap visible-state hash for `rev`. Each is small and tested against libghostty state.
- `main.go`: `live` and `ctl` subcommands. `ctl` is a thin client with no cgo dependency.
- Boundaries test: add `internal/live`; `ctl` imports only the protocol types.
- Docs: `docs/live.md` (protocol reference), a guide page, `SKILL.md` section, CHANGELOG entry.

### Security

The socket lives in a directory created with mode 0700, the socket itself 0600; `--socket` paths in
other directories must be in a directory owned by the user and not group/world-writable, or `live`
refuses to start. No TCP. Anyone who can reach the socket can type into the program, which is the
point, so it's the user's alone.

## Testing

- Protocol: table tests of every op against a small test program (the existing test helpers).
- `render` additions: unit tests per method; golden frames unchanged.
- Waits: timeout, current-state match, stable-for, exit.
- Recording: cast round-trips through `asciicast`; control log is complete; keyframes re-render to
  the same text through `.ansi`.
- Tape export: an exported tape replays through `ntrecord` and reaches the same final screen text.
- Integration: drive a Bubble Tea fixture end to end through `ctl`.

## What's left to the builder

Exact JSON field names beyond those shown, `ctl` flag spelling and output formatting, the event
streaming framing, how `Session` is factored, the default keyframe cadence, and the hash used for
`rev`.

## Follow-ups (not this design)

- ntgym "use" tasks: jackspratslean question tasks graded against the bundle, with UX notes, and
  a recorded human baseline.
- booba-beanstalk: move to booba / ntwebterm, then adopt the keyframe format and attach to live
  sessions over `sip` (observers, pairing an agent with a human).
- An MCP adapter over `ctl`.
- Resize; `--detach`; booba terminal actions; a human-input key decoder and human tape export;
  Kitty image retransmission in `.ansi` keyframes; pairing a human and an agent on one session.
