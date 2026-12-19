# ntrecord Live Mode Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `ntrecord live -- <program>` runs a program on a PTY with a local control socket, and `ntrecord ctl <op>` drives and observes it (keys, text, paste, mouse, screen, styled cells, screenshots, images, status, waits), while the session is always recorded (cast with input and markers, control log, keyframes) and can be exported as a VHS tape.

**Architecture:** Shared program-start and hangup helpers are extracted from `record.Run` with no behavior change. A new `record.Session` gives live mode its own event loop (PTY output → renderer → cast → visible-state revision) with exclusive, serialized access to the renderer. `internal/live` holds the socket server, protocol, handlers, waits, control log, keyframes, and tape export. `render` gains deliberate read-only methods, plus mouse encoding. `main.go` adds `live` and `ctl`.

**Tech Stack:** Go 1.26+, cgo + libghostty-vt (only in `render`), `asciicast`, Unix sockets, JSON lines.

**Spec:** `docs/superpowers/specs/2026-12-19-live-control-design.md`

## Global Constraints

- Only `render` imports libghostty. Only `internal/record` (and existing exec owners) use `os/exec`. Every new package gets a rule in `internal/boundaries/boundaries_test.go`.
- `render` and `asciicast` are public libraries: new exported names exactly as in this plan; `task test:library` must pass (with and without cgo for `asciicast`).
- Tape mode's behavior must not change: `task ci`, the VHS corpus tests and `task test:golden` stay green after every task.
- Protocol name `ntrecord.live/v1`. Error codes exactly: `timeout`, `exited`, `bad_request`, `unknown_key`, `rev_expired`, `read_only`, `mouse_off`, `internal`.
- `ctl` exit codes: 0 ok, 1 request failed, 2 bad invocation, 3 wait timed out.
- Socket: in a directory created 0700 (default `$XDG_RUNTIME_DIR/ntrecord`, else `os.MkdirTemp("", "ntrecord-live-")`), socket mode 0600; a `--socket` path whose directory is group/world-writable or not owned by the user is refused. No TCP.
- `rev` bumps only on visible change (cells text/style, cursor row/col/visibility, title, alt-screen, placements, program statuses). Ring of the last 256 revs' screens.
- Fixed size for a session's life (no resize in v1). Realtime only (no deterministic mode in live).
- Docs: `skills/ntrecord/SKILL.md` quotes flags and errors verbatim; update it in Task 10. CHANGELOG under `Unreleased`.
- Run single-package tests with the native env: `export PKG_CONFIG=$PWD/scripts/pkg-config.sh PKG_CONFIG_PATH=$PWD/.deps/libghostty-vt/lib/pkgconfig CGO_ENABLED=1` then `go test -run <Name> ./<pkg>` (written below as `GT -run <Name> ./<pkg>`).

## Review Focus

- **Program exits while a wait is pending:** the wait returns error code `exited` (with exit status and last screen), not `timeout`. Test in Task 6.
- **Client disconnects mid-wait or mid-stream:** its waiter and subscription are removed; the session loop never blocks on it. Test in Task 6.
- **Output flood** (a program writing megabytes per second): the loop keeps draining the PTY; the visible-state hash runs once per drained batch, not per read; `wait text` still sees the final screen. Test in Task 4.
- **Stale or contested socket path:** a leftover socket file with no listener is replaced; one with a live listener makes `live` refuse with a clear error. Test in Task 8.
- **A screen that never changes:** `wait stable` measures from the later of the last rev change and the wait's start, so it returns after the duration even if nothing ever changed. Test in Task 6.

---

## File Structure

```
render/live.go              # Cells, Cursor, Title, AltScreen, Placements, PlacementImage, VisibleHash
render/mouse.go             # Mouse encoding
render/live_test.go, render/mouse_test.go
asciicast/cast.go           # + Writer.Input, Writer.Marker
internal/record/program.go  # startProgram / (*program).hangup, extracted from Run
internal/record/session.go  # (existing file: rename to sessionsig.go) ; new Session in livesession.go
internal/record/livesession.go, livesession_test.go
internal/live/proto.go      # Request, Response, Error, op argument/result types, codes
internal/live/server.go     # Listen, connections, dispatch
internal/live/ops.go        # handlers
internal/live/wait.go       # waiters
internal/live/log.go        # control.jsonl
internal/live/keyframe.go   # keyframes
internal/live/export.go     # tape export
internal/live/*_test.go
main.go                     # live, ctl subcommands; ctl client in ctl.go
docs/live.md, docs/hugo/content/guide/live.md, skills/ntrecord/SKILL.md, CHANGELOG.md, AGENTS.md
```

---

### Task 1: `render` read API and mouse encoding

**Files:** Create `render/live.go`, `render/mouse.go`, `render/live_test.go`, `render/mouse_test.go`.

**Interfaces — Produces (exported, exactly):**
```go
type ColorKind uint8                    // ColorDefault, ColorPalette, ColorRGB
type Color struct{ Kind ColorKind; Index uint8; R, G, B uint8 }
type Style struct{ FG, BG Color; Bold, Faint, Italic, Underline, Blink, Inverse, Invisible, Strikethrough bool }
type Run struct{ Col, Len int; Style Style }
type Cursor struct{ Row, Col int; Visible bool }
type Placement struct{ ID uint32; Row, Col, Rows, Cols, PixelWidth, PixelHeight int; Hash string } // Hash: "sha256:<hex>" of the decoded RGBA
func (r *Renderer) Cells(row, col, rows, cols int) (lines []string, runs [][]Run, err error) // rows/cols 0 = to the edge; colors as the program set them
func (r *Renderer) Cursor() (Cursor, error)
func (r *Renderer) Title() string
func (r *Renderer) AltScreen() (bool, error)
func (r *Renderer) Placements() ([]Placement, error)
func (r *Renderer) PlacementImage(p Placement) (image.Image, error)
func (r *Renderer) VisibleHash() (uint64, error) // FNV-1a over Cells(all), Cursor, Title, AltScreen, Placements, ProgramStatuses
var ErrMouseOff = errors.New("render: the program has not enabled mouse reporting")
func (r *Renderer) Mouse(action string, row, col, button, delta int) ([]byte, error) // action: click|down|up|move|scroll
```

- [ ] **Step 1: Failing tests** (`render/live_test.go`): `TestCellsTextAndRuns` (write `"\x1b[1;31mAB\x1b[0m \x1b[38;2;1;2;3mC"`; lines[0]=="AB C"; runs show bold + palette index 1 for `AB`, default for space, RGB 1,2,3 for `C`); `TestCellsRegion`; `TestCursorAndVisibility` (`\x1b[3;5H` → Row 2, Col 4; `\x1b[?25l` → Visible false); `TestTitle` (`\x1b]2;hello\x07` → "hello"); `TestAltScreen` (`\x1b[?1049h` → true; `l` → false); `TestPlacements` (feed `render/testdata/kitty.apc` → one placement, non-empty Hash, `PlacementImage` bounds equal PixelWidth/Height); `TestVisibleHashIgnoresRedraw` (same frame redrawn → same hash; one char changed → different). `render/mouse_test.go`: `TestMouseOffByDefault` (ErrMouseOff); `TestMouseSGR` (enable `\x1b[?1000h\x1b[?1006h`; click at row 2 col 4 → `"\x1b[<0;5;3M\x1b[<0;5;3m"`); `TestMouseScroll` (delta −1 → button 64).
- [ ] **Step 2:** `GT -run 'TestCells|TestCursor|TestTitle|TestAltScreen|TestPlacements|TestVisibleHash|TestMouse' ./render` → FAIL (undefined).
- [ ] **Step 3:** Implement with the existing render state (`r.state`, `r.rows`, `r.cells`, the placement code in `render.go`). Title: use libghostty's title if the binding exposes it; otherwise track OSC 0/2 in `Write`. Mouse: use a libghostty mouse encoder if the binding has one; otherwise encode X10/SGR from the terminal's mouse-tracking and SGR-mode state (modes 1000/1002/1003, 1006), `ErrMouseOff` when no tracking mode is set.
- [ ] **Step 4:** Same command → PASS; then `task test:golden` and `task test:library` → PASS (no visual change).
- [ ] **Step 5:** Commit `feat(render): read styled cells, cursor, title, alt screen, placements; mouse encoding`.

### Task 2: `asciicast` input and marker events

**Files:** Modify `asciicast/cast.go`; Test `asciicast/cast_test.go`.

**Produces:** `func (w *Writer) Input(at time.Duration, b []byte) error` (code `"i"`), `func (w *Writer) Marker(at time.Duration, label string) error` (code `"m"`). Both respect the nondecreasing-time rule of `Output`.

- [ ] **Step 1:** Failing tests `TestWriterInputAndMarker` (write o, i, m, o; read back codes, data and times in order) and `TestWriterInputKeepsTimeOrder` (an earlier `at` is clamped as `Output` does).
- [ ] **Step 2:** `go test -run TestWriter ./asciicast` → FAIL. **Step 3:** implement via the existing `event`. **Step 4:** PASS, plus `task test:library`.
- [ ] **Step 5:** Commit `feat(asciicast): write input and marker events`.

### Task 3: Extract program start and hangup from `Run` (no behavior change)

**Files:** Create `internal/record/program.go`; modify `internal/record/record.go`; rename `internal/record/session.go` → `internal/record/sessionsig.go` (it holds `sessionMembers`/`endSession`; the name `Session` goes to Task 4).

**Produces:**
```go
type program struct{ cmd *exec.Cmd; ptmx *os.File; exit chan struct{}; exitErr error; sid int }
func startProgram(cfg tape.Config, command []string, cols, rows, width, height int) (*program, cleanup func(), err error) // terminfo dir, environment, Require, lookPath, pty.StartWithSize, pollablePTY, the cmd.Wait goroutine
func (p *program) hangup()           // the existing close-ptmx → SIGHUP session → grace → SIGKILL sequence
```

- [ ] **Step 1:** Run `task ci` and save the result as the baseline (all PASS).
- [ ] **Step 2:** Move the code from `Run` into `startProgram`/`hangup` and call them from `Run`. Change no observable behavior: the same environment, errors, order of operations and timeouts.
- [ ] **Step 3:** `task ci && task test:golden` → PASS, identical to the baseline. Corpus tests unchanged.
- [ ] **Step 4:** Commit `refactor(record): extract program start and hangup from Run`.

### Task 4: `record.Session`, the live event loop

**Files:** Create `internal/record/livesession.go`, `internal/record/livesession_test.go`.

**Interfaces:**
- Consumes: `startProgram`, `hangup` (Task 3); `render` additions (Task 1); `asciicast.Writer.Input/Marker` (Task 2).
- Produces:
```go
type SessionOptions struct {
    Config  tape.Config // size, theme, fonts as for record
    Command []string
    Dir     string      // session.cast written here
    Input   io.Reader   // non-nil: a human drives (interactive)
    Output  io.Writer   // the human's terminal
}
type SessionEvent struct{ Kind string /* "rev","exit" */; Rev uint64; At time.Duration; ExitErr error }
type Session struct{ /* unexported */ }
func StartSession(ctx context.Context, o SessionOptions) (*Session, error)
func (s *Session) View(fn func(r *render.Renderer, rev uint64) error) error // exclusive access, serialized with output
func (s *Session) Send(b []byte) error            // queued to the PTY in order; recorded as an "i" event
func (s *Session) Encode(fn func(r *render.Renderer) ([]byte, error)) error // encode (Key/Paste/Mouse) under the lock, then Send
func (s *Session) Mark(label string) error        // "m" event
func (s *Session) Subscribe() (<-chan SessionEvent, func()) // unsubscribe func; a slow subscriber is dropped, never blocks the loop
func (s *Session) Rev() uint64
func (s *Session) Elapsed() time.Duration
func (s *Session) Interactive() bool
func (s *Session) Done() <-chan struct{}
func (s *Session) Stop(sig syscall.Signal) error  // hangup, finalize cast (End), return the program's exit error
```

The loop drains PTY output in batches: for each batch, `r.Write`, write terminal replies (`TakeReplies`) back to the PTY, `cast.Output`, then one `VisibleHash`; a changed hash bumps `rev` and publishes a `"rev"` event. Interactive mode forwards the human's input (recording `"i"`) and mirrors output to `Output`, as `record` does.

- [ ] **Step 1: Failing tests:** `TestSessionRevOnlyOnVisibleChange` (program prints "a", then rewrites the same frame 50 times, then prints "b": exactly two rev bumps after the first); `TestSessionSendAndView` (`cat` echoes typed text; View sees it); `TestSessionCastHasInputAndMarker`; `TestSessionStopReturnsExit` (`sh -c 'exit 3'` → error mentions "exit status 3", `Done` closed); `TestSessionFloodKeepsDraining` (program writes 20 MiB then "END"; View eventually sees "END" within 10s; rev bumps ≤ number of batches); `TestSessionSlowSubscriberDropped`.
- [ ] **Step 2:** `GT -run TestSession ./internal/record` → FAIL. **Step 3:** implement. **Step 4:** PASS; `task ci` PASS.
- [ ] **Step 5:** Commit `feat(record): Session, a live event loop with visible-state revisions`.

### Task 5: Protocol types and control log

**Files:** Create `internal/live/proto.go`, `internal/live/log.go`, tests; add `"internal/live"` to boundaries: `{internal: []string{"internal/record", "render", "asciicast", "internal/tape"}}`.

**Produces:**
```go
const Protocol = "ntrecord.live/v1"
type Request struct{ ID int `json:"id"`; Op string `json:"op"`; Args json.RawMessage `json:"-"` } // args are the other top-level fields
type Response struct{ ID int `json:"id"`; OK bool `json:"ok"`; Result any `json:"result,omitempty"`; Error *Error `json:"error,omitempty"` }
type Error struct{ Code string `json:"code"`; Message string `json:"message"` }
// code constants: CodeTimeout, CodeExited, CodeBadRequest, CodeUnknownKey, CodeRevExpired, CodeReadOnly, CodeMouseOff, CodeInternal
// per-op Args/Result structs: ScreenArgs{Scope string; Region *Region; Cells bool}, Region{Row,Col,Rows,Cols int},
// ScreenResult{Rev uint64; Lines []string; Runs [][]render.Run; Cursor render.Cursor; Title string; AltScreen bool; Cols, Rows int},
// DiffArgs{Since uint64; Cells bool}, DiffResult{Rev uint64; Changed map[int]string; Runs map[int][]render.Run},
// KeyArgs{Keys []string; Repeat int; Interval Duration}, TypeArgs{Text string; Interval Duration}, PasteArgs{Text string},
// MouseArgs{Action string; Row, Col, Button, Delta int}, WaitArgs{Text string; Scope string; Region *Region; Stable Duration; Status *StatusMatch; Exit bool; Timeout Duration},
// StatusMatch{State, App, ID, Kind string}, WaitResult{Rev uint64; Matched string; Exit *int}, ShotArgs{Path string}, ShotResult{Path string; PNG []byte},
// MarkArgs{Note string}, ExportArgs{Format, Path string}, StopArgs{Signal string}, HelloResult{Protocol, Session, Program string; Cols, Rows int; Started time.Time}
type Duration time.Duration // JSON "5s" / "300ms"
func DecodeRequest(line []byte) (Request, error)       // unknown op is not an error here
func (r Request) Bind(v any) error                     // strict: unknown fields → bad_request
type Log struct{ /* control.jsonl writer, safe for concurrent use */ }
func OpenLog(path string) (*Log, error)
func (l *Log) Record(at time.Duration, conn int, req Request, resp Response, revBefore, revAfter uint64) error
```

- [ ] **Step 1:** Failing tests: `TestDecodeRequestTopLevelArgs` (`{"id":1,"op":"key","keys":["Down"]}` binds to KeyArgs), `TestBindRejectsUnknownField`, `TestDurationJSON`, `TestLogLines` (two records → two JSON lines with ts, conn, op, ok, rev_before, rev_after).
- [ ] **Step 2:** FAIL → **Step 3:** implement → **Step 4:** PASS (`go test ./internal/live` needs the native env because of `render` types; use GT).
- [ ] **Step 5:** Commit `feat(live): protocol types and control log`.

### Task 6: Server, handlers and waits

**Files:** Create `internal/live/server.go`, `ops.go`, `wait.go`, tests.

**Produces:**
```go
type Server struct{ /* unexported */ }
func Listen(socketPath string, s *record.Session, dir string, opt ServerOptions) (*Server, error) // ServerOptions{KeyframeEvery time.Duration; ReadOnly bool}
func (sv *Server) Serve(ctx context.Context) error   // until ctx done, stop op, or (if ExitWithProgram) program exit
func (sv *Server) Close() error
```
Handlers: `hello`, `screen`, `diff` (ring of 256 rev screens kept from Subscribe), `shot` (`r.Frame` → PNG; path or base64), `images`, `status`, `key` (each name through `r.Key`; `unknown_key` on error), `type` (`r.TypeRune` per rune, `Interval` between), `paste`, `mouse` (`mouse_off`), `keyframe` (Task 7 fills in; until then `internal`), `mark`, `events` (stream of `{"event":...}` lines until the client closes), `export` (Task 9; until then `internal`), `stop`, `wait`. Input ops return `read_only` when the session is interactive. Each connection handles one request at a time; waits are per connection, each with its own deadline.

Waits: `text` matches `regexp` against `Text(scope)` or `Cells(region)` on each rev event and at start; `stable` returns when no rev change has happened for the duration, measured from max(last rev change, wait start); `status` uses the same matching as `Wait+Status`; `exit` returns the exit code. A wait ends with `timeout` (message includes the pattern and the last screen text) or `exited` if the program ends first.

- [ ] **Step 1:** Failing tests (a test helper starts a Session running `/bin/sh -c` scripts and a Server on a temp socket, and speaks the protocol): `TestHello`, `TestScreenAndCells`, `TestKeyTypePasteReachProgram` (`cat -v` shows them), `TestUnknownKey`, `TestWaitTextNow` (already on screen → immediate), `TestWaitTextLater`, `TestWaitTimeoutMessage`, `TestWaitStableWithSpinner` (program redraws the same frame every 10ms forever → `stable 200ms` returns ~200ms), `TestWaitStableNeverChanges`, `TestWaitExitedWhilePending` (code `exited`), `TestDiffSinceAndExpired`, `TestTwoClientsWaitAndType` (client A waits for "X", client B types "X"), `TestClientDisconnectMidWait` (no goroutine leak: session keeps serving a third client), `TestReadOnlyInteractive`, `TestShotWritesPNG`, `TestStopReturnsExitAndFinalizes`, `TestControlLogComplete` (every request appears in control.jsonl).
- [ ] **Step 2:** FAIL → **Step 3:** implement → **Step 4:** PASS (`GT -run . ./internal/live`), `task ci` PASS.
- [ ] **Step 5:** Commit `feat(live): socket server, handlers and waits`.

### Task 7: Keyframes

**Files:** Create `internal/live/keyframe.go`, test.

**Produces:** `type Keyframe struct{ V int; Rev uint64; T float64; Cols, Rows int; Cursor render.Cursor; Title string; AltScreen bool; Lines []string; Runs [][]KRun; Images []KImage; Status []render.ProgramStatus }` with `KRun{Col, Len int; FG, BG *KColor; Bold, Faint, Italic, Underline, Inverse, Strikethrough bool}`, `KColor{Idx *int \`json:"idx,omitempty"\`; RGB string \`json:"rgb,omitempty"\`}` (nil = default), `KImage{ID uint32; Row, Col, Rows, Cols int; Hash string}`; `func WriteKeyframe(dir string, s *record.Session) (path string, rev uint64, err error)` writes `keyframes/NNNNNN.json`, `keyframes/NNNNNN.ansi` (text + SGR redraw: clear, home, per-line SGR runs, cursor position and visibility, alt-screen not re-entered), and each new image as `keyframes/images/<hex>.png`. The server writes one every `KeyframeEvery` (default 10s; skipped when rev unchanged since the last) and on `keyframe`.

- [ ] **Step 1:** Failing tests: `TestKeyframeJSONShape` (fields and color forms: palette → `{"idx":1}`, RGB → `{"rgb":"#010203"}`, default → absent), `TestKeyframeANSIRoundTrip` (feed the `.ansi` into a fresh `render.Renderer` of the same size → `Text("Screen")` equals the keyframe's lines joined), `TestKeyframeImagesStoredOnce`, `TestPeriodicKeyframesSkipUnchanged`.
- [ ] **Step 2:** FAIL → **Step 3:** implement → **Step 4:** PASS.
- [ ] **Step 5:** Commit `feat(live): keyframes with engine-neutral JSON, ANSI redraw and image blobs`.

### Task 8: CLI: `ntrecord live` and `ntrecord ctl`

**Files:** Modify `main.go`; create `ctl.go`, `live_cli_test.go`; boundaries: add `"internal/live"` to `"."`'s internal list.

**Produces:**
- `ntrecord live [--socket PATH] [--info PATH] [--dir DIR] [--cols N] [--rows N] [--theme NAME] [--font-size N] [--keyframe-every D] [--interactive] [--exit-with-program] -- <program> [args...]`: prints `socket: <path>` and `dir: <dir>` once listening; writes `--info` JSON `{"socket","pid","dir","session"}` atomically; `session.json` in the dir; serves until `stop`, SIGINT/SIGTERM (finalize), or program exit with `--exit-with-program`. Socket rules from Global Constraints; a stale socket file (connect fails) is removed; a live one → error `socket <path> is in use by another ntrecord live session`.
- `ntrecord ctl [--socket PATH | --info PATH] [--json] <op> [args]` with positional-friendly forms: `ctl screen [--cells] [--region r,c,rows,cols]`, `ctl key Down Down Enter`, `ctl type "text"`, `ctl paste "text"`, `ctl mouse click ROW COL`, `ctl wait --text RE [--scope Screen|Line] [--timeout 5s]`, `ctl wait --stable 300ms`, `ctl wait --exit`, `ctl shot [PATH]`, `ctl images`, `ctl status`, `ctl diff SINCE`, `ctl keyframe`, `ctl mark NOTE`, `ctl events [--since N]`, `ctl export tape PATH`, `ctl stop`. `--socket` defaults to `$NTRECORD_LIVE_SOCKET`. Exit codes per Global Constraints.

- [ ] **Step 1:** Failing tests: `TestLiveAndCtlEndToEnd` (build the binary in TestMain as existing CLI tests do; start `live --info f -- /bin/sh -c '<a tiny menu script reading keys>'`; drive with `ctl key/type/wait/screen`; `ctl stop`; artifacts exist: session.json, session.cast, control.jsonl, keyframes/), `TestCtlExitCodes` (bad op → 2, failed request → 1, wait timeout → 3), `TestLiveRefusesUnsafeSocketDir` (world-writable dir), `TestLiveReplacesStaleSocket`, `TestLiveRefusesLiveSocket`, `TestInfoFileAtomic`.
- [ ] **Step 2:** FAIL → **Step 3:** implement → **Step 4:** PASS; `task ci` PASS.
- [ ] **Step 5:** Commit `feat: ntrecord live and ntrecord ctl`.

### Task 9: Tape export

**Files:** Create `internal/live/export.go`, test.

**Produces:** `func ExportTape(dir string, w io.Writer) error` reading `session.json` and `control.jsonl` (+ the keyframe/rev screens it recorded) and writing: `Set Shell bash`, `Set Columns`/`Set Rows`/`Set Theme` from the session, `Hide`, `Type "<program args, shell-quoted>"`, `Enter`, `Wait+Screen@10s /<first non-empty line of the first screen, regexp-quoted>/`, `Show`; then per successful input request: `key` → key commands (with `@interval` and count when repeated), `type` → `Type "…"` (quote-safe delimiter chosen per the tape syntax rules), `paste` → `Type` with a comment that it was a paste; after each, `Wait+Screen@10s /<a line present in the screen after the request and absent before it>/` when one exists; `shot` → `Screenshot <name>.png`; `mark` → `# mark: <note>`; mouse, `wait stable`, `diff` → comments. The `export` op calls it.

- [ ] **Step 1:** Failing tests: `TestExportReplays` (record a session through the server driving a small menu script; export; parse the tape with `internal/tape` (valid); run it through `record.Run` with a `.txt` output; the last frame's text equals the last keyframe's text before stop), `TestExportQuotesSafely` (typed text containing `"`, `'` and backtick), `TestExportCommentsUnsupported`.
- [ ] **Step 2:** FAIL → **Step 3:** implement → **Step 4:** PASS.
- [ ] **Step 5:** Commit `feat(live): export a session as a VHS tape`.

### Task 10: Docs, skill, changelog

**Files:** Create `docs/live.md` (protocol reference: every op, args, results, error codes, events, artifacts, keyframe format, security), `docs/hugo/content/guide/live.md` (with `title`, `weight`, link from `guide/_index.md`); modify `skills/ntrecord/SKILL.md` (a "Driving a TUI live" section quoting the flags and error messages verbatim), `CHANGELOG.md` (`Unreleased`), `AGENTS.md` (architecture: Session, internal/live, boundary rule).

- [ ] **Step 1:** Failing test `TestSkillMentionsLive` in the existing skill tests (asserts the skill documents `ntrecord live`, `ntrecord ctl`, and the error text `socket … is in use by another ntrecord live session`).
- [ ] **Step 2:** FAIL → **Step 3:** write the docs → **Step 4:** PASS; `task ci` PASS.
- [ ] **Step 5:** Commit `docs: live mode reference, guide page and skill`.

---

## Self-review notes

- Spec coverage: commands/flags → 8; protocol ops → 5, 6; rev semantics and ring → 4, 6; waits → 6; recording (cast i/m, control log, keyframes) → 2, 4, 5, 7; humans/interactive read-only → 4, 6, 8; tape export → 9; security → 8; code layout and boundaries → 3–8; docs/skill → 10. Non-goals (resize, detach, actions, key decoder, MCP, network) have no tasks.
- Ruling vs spec: the spec says "factor the session core out of Run into a Session that both tape mode and live mode drive". This plan extracts the shared, risky parts (program start, environment, hangup) and gives live mode its own loop; moving `Run` onto `Session` is a follow-up, because a rewrite of `Run`'s loop risks tape behavior the VHS corpus and golden frames guard.
- The spec's "ctl is a thin client with no cgo dependency" is dropped: `ctl` ships in the one `ntrecord` binary, which links cgo anyway; its code path uses no cgo.
