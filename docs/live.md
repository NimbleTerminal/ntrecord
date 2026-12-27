# Live mode: the control protocol

`ntrecord live -- <program>` runs a program on a PTY with a local control
socket. `ntrecord ctl` is a client for it; any program can speak the protocol
directly. The tape language stays VHS-compatible; this protocol is separate and
more expressive (`export tape` is where the two meet).

## Starting a session

```
ntrecord live [--socket PATH] [--info PATH] [--dir DIR] [--cols N] [--rows N]
              [--theme NAME] [--font-size N] [--keyframe-every D] [--interactive]
              [--linger D | --exit-with-program] [--detach] -- <program> [args...]
```

- `--detach` runs the same `live` (without `--detach`) in its own session in
  the background, with its output in a private `live.log`, and returns once the
  server is ready, printing `{"socket","pid","dir","session","log"}` as one JSON
  line; it fails with the log if the session ends first. It refuses
  `--interactive`. The caller's shell is not held open: there is nothing to
  wait for after it returns.

- A server removes its socket when it stops, only if the file is still its own:
  a new `live` may already be listening at the same path.
- The socket lives in a private directory (`$XDG_RUNTIME_DIR/ntrecord`, else a new
  temp directory) unless `--socket` names one. The socket is mode 0600; a socket
  in a directory that isn't yours, or that others can write to, is refused. A
  leftover socket with no listener is replaced; one with a listener is refused.
- `--info` gets `{"socket","pid","dir","session"}` once the server is ready. The
  session removes the file when it ends, unless a newer one has replaced it.
- `live` serves until a client sends `stop`, it gets SIGINT/SIGTERM, or the
  program has exited and `--linger` (default 30s) has passed: during the linger
  clients can still read the last screen and the exit, and a `wait --exit`
  already waiting gets its answer. `--linger forever` serves until a `stop`;
  `--exit-with-program` (`--linger 0`, implied by `--interactive`) stops as soon
  as the program exits. An `--interactive` session first lets a slow terminal
  take the rest of the output, unless it is told to stop. Lingering keeps a
  session started in the background (by an agent harness that waits for its
  background tasks, say) from running on after its program is gone.
  A program has exited when its own process ends, even if a background job it
  left still holds the terminal; what such a job writes afterwards is dropped.
  Requests in flight when it stops still get their responses. On SIGINT/SIGTERM
  it ends the program first, so `events` streams deliver the exit; a `stop`
  whose client hangs up before the answer still stops the server. It prints `socket:`, `dir:` and,
  at the end, `exit:`; the program's exit status is also in `session.json`.
- The size starts at `--cols`×`--rows` (120×36). With `--interactive` and no
  size flags, it is your terminal's size and follows it as you resize the
  window. Otherwise `resize` changes it: the screen reflows, the program gets
  SIGWINCH, the cast records an `r` event, and a new revision begins.
  Two limits follow: ntrecord can't yet render a cast with resizes to video
  (playback keeps one grid), and an exported tape keeps the starting size,
  with each resize left as a comment.

## Go client

`nimbleterminal.dev/ntrecord/live` is the protocol and a client for it, in
plain Go (no cgo, nothing from the terminal engine), so any program can drive
a session:

```go
c, err := live.DialInfo(ctx, "/tmp/s.json") // waits for a session that is starting
if err != nil { ... }
defer c.Close()
c.Key(ctx, live.KeyArgs{Keys: []string{"Down", "Enter"}})
w, err := c.Wait(ctx, live.WaitArgs{Text: "Ready", Timeout: live.For(10 * time.Second)})
if live.ErrorCode(err) == live.CodeTimeout { ... }
scr, _ := c.Screen(ctx, live.ScreenArgs{Cells: true})
ev, _ := c.Events(ctx, live.EventsArgs{Frames: true}) // its own connection
for { e, err := ev.Next(); if err == io.EOF { break }; ... }
```

Every op has a method taking its arguments struct; `Call` sends any op. A
refused request is a `*live.Error` with a stable `Code`. A client is safe for
concurrent use (calls take turns). A call whose context ends abandons the
request and closes the connection; the next call reconnects. A call still
waiting for its turn just returns. `Close` interrupts a call in flight, which
returns `ErrClosed`. Relative paths
for `Shot` and `Export` are made absolute in the client's working directory.

## Wire format

One JSON object per line each way. A request has an `op`, an optional `id` (a
number or a string, echoed exactly in the response), and the op's arguments as
other top-level fields; unknown fields are an error, and so are values that
would have no effect. A response is `{"id","ok","result"}` or
`{"id","ok":false,"error":{"code","message"}}`, never both. A request line may be
up to 4 MiB; a longer one is `bad_request` (without its `id`), and the
connection goes on.
Each connection handles one request at a time, in order; several connections
may be open, and their requests interleave. A client may shut its sending side
after its last request and still read the answers (`printf '{"op":"hello"}\n' |
nc -U SOCKET`). Closing the connection abandons the request in progress: a wait
ends, and input spread out by an `interval` stops where it is. Durations are Go strings: `"300ms"`.

Protocol name: `ntrecord.live/v1`.

## Conventions

NimbleTerminal's local control protocols (this one, and `ntconsole`'s
`remote`) share these conventions, so an agent that knows one knows the
shape of the other:

- One JSON object per line, UTF-8, over a Unix socket in a private
  directory, for the same user; the protocols have no authentication of their
  own.
- A protocol is named `<project>.<name>/v<N>`: this one is `ntrecord.live/v1`.
- Requests name an `op` and may carry an `id`, a number or a string, which
  the answer echoes exactly.
- A failure has a stable, machine-readable `code` and a `message` written
  for whoever reads it.
- A program's state that clients wait on is reported as OSC 7501 statuses:
  `working` while busy, `blocked` while waiting for an answer. `wait --status`
  then works on any program that reports it, whatever its own protocol.

They differ where their jobs differ. Here a client asks and the server
answers each request (`hello` describes the session); `ntconsole remote`
greets first and streams events, because a console's log is the product.

## Revisions

Every **visible** change bumps `rev`: cell text or style, cursor position or
visibility, title, alternate screen, image placements, or program status.
Output that changes nothing visible (a spinner redrawing the same frame) does
not.

Each revision's state (text, style runs, cursor, title, alternate screen) is
kept as it was when the revision was made, for the last 256 revisions. `screen`
with `rev`, `diff` and `events` read from that history, so a client can always
get the exact frame for a revision it was told about while it is kept. For a rev
older than that `screen` is `rev_expired`, `diff` answers with the whole screen
and `full`, and `events` sends a gap; one that hasn't happened yet is
`bad_request` (for all three, and for `wait`'s `after`). Past revisions keep whole rows: a column region needs the
current screen (omit `rev`).

## Frames

`events` is answered first, like any request, with `{"rev"}`, the revision
current when the subscription began; the events follow on the same connection.

`events` with `frames` (or `cells`, which adds style runs) puts the frame in
every `rev` event, so a viewer can follow the screen without asking for it.
Every revision is sent, in order. A slow consumer is never skipped silently:
revisions it missed are sent from history, and any no longer kept are reported
as `{"event":"gap","from":A,"to":B}`; fetch nothing for those, take the next
frame. `since` replays every kept revision after the one given (a reconnecting
viewer passes the last rev it saw; `since: 0` replays all that are kept);
without `since` the stream starts with the current revision (rev 0 on a blank
screen, so a viewer can draw at once). A `since` later than the current
revision is `bad_request`. A gap event's `rev` is the revision current when it
was sent. The stream ends after the `exit` event;
subscribing after the program has exited gets the exit at once.

## Ops

| Op | Arguments | Result |
|---|---|---|
| `hello` | | `protocol`, `ntrecord` (the server's version: a session can outlive an upgrade), `session`, `program`, `cols`, `rows`, `started`, `interactive` |
| `screen` | `rev` (a past revision), `scope` (`Screen`\|`Line`, the cursor's row; not with `region`), `region` {`row`,`col`,`rows`,`cols`} (the whole rectangle inside the screen, else `bad_request`), `cells` | `rev`, `lines`, `runs` (with `cells`: {`col`,`len`,`text`,`style` {`fg`,`bg`,`bold`,...}}, colors as in keyframes), `cursor` {`row`,`col`,`visible`}, `title`, `alt_screen`, `cols`, `rows`, `images` (how many Kitty images are on screen now, when there are any; not with a past `rev`) |
| `diff` | `since` | `rev`, `changed` {line index: text}; `full` if `since` is no longer kept: `changed` then holds every row |
| `shot` | `path` | `path` of a PNG of the current frame, Kitty images included (default: `<dir>/shots/`) |
| `images` | | `images`: Kitty placements (`id`, `row`, `col`, `rows`, `cols`, `pixel_width`, `pixel_height`, `hash`, and `virtual` for Unicode-placeholder images, bounded by the cells showing them); `[]` when there are none |
| `status` | | `statuses`: OSC 7501 program statuses, with `progress` (0 to 100) only if the program gave one (working and blocked ones are cleared when the program exits) |
| `key` | `keys` (names, chords or single characters: `Down`, `Ctrl+C`, `Shift+Tab`, `F5`, `+`, `Ctrl++`), `repeat`, `interval`; every name is checked first, so `unknown_key` means nothing was sent | `rev`, `before` |
| `type` | `text`, `interval` | `rev`, `before` |
| `paste` | `text` | `rev`, `before` (bracketed paste when the program enabled it) |
| `mouse` | `action` (`click`\|`down`\|`up`\|`move`\|`scroll`), `row`, `col`, `button`, `delta` | `rev`, `before`; `mouse_off` if the program hasn't enabled mouse reporting |
| `wait` | one of `text` (regexp, with `scope`/`region`), `stable` (duration), `status` {`state`,`app`,`id`,`kind`}, `exit`; `after` (with `text` or `status`): match only what changed after this revision; plus `timeout` (default 30s; `"0s"` looks once); a region outside the screen is `bad_request` | `rev`, `matched`, `exit`, `signal` |
| `keyframe` | | `path`, `rev` |
| `mark` | `note` | `rev`; a labelled marker in the cast |
| `resize` | `cols`, `rows` (an input op: `read_only` when a person drives) | `rev`, `before`, once the program has redrawn |
| `scrollback` | `from` (0 is the oldest row kept; omitted: the rows nearest the screen), `count` (default 100, at most 10000), `cells` | `total`, `from`, `lines`, `runs` (with `cells`); history of the main screen (the alternate screen keeps none), not part of revisions |
| `events` | `since`, `frames`, `cells` | `rev`, then the connection becomes a stream of `{"event":"rev"\|"gap"\|"exit","rev","t","exit","signal","from","to"}` lines; with `frames`, rev events add `lines`, `cursor`, `title`, `alt_screen`, `cols`, `rows` (and `runs` with `cells`) |
| `export` | `format` (`tape`), `path`; refused for `--interactive` sessions (the person's input is only in the cast) | `path` |
| `stop` | `signal` (`HUP` default, `INT`, `TERM`, `KILL`): sent to the program and its session, which get 2s to exit before the hangup | `exit`; `stopped` and `signal` when the program was still running and stop ended it (its exit then comes from that signal and is not an error); otherwise the program's own `exit` and `signal`; `error` only for a failure to finish the recording, or the program's own failure when it had exited before stop |

Input ops (`key`, `type`, `paste`, `mouse`, `resize`) return `read_only` in
an `--interactive` session. They answer after waiting for the screen to
settle (300ms with no change, or 50ms after the last one), so the control log
records what the input produced. `settle` caps that wait per request, and
`ntrecord live --settle D` for the session (default 1s); `"0s"` answers as
soon as the input is queued: fast for tests, but the log's `screen_after`, and
so an exported tape's waits, may then predate the program's reaction.

An `exit` is the program's status, or 128+N when signal N ended it, as shells
report it; `signal` then names it (`"exit":137,"signal":"KILL"`).

Input ops also return `before`, the revision from before the input was sent.

`wait` returns as soon as its condition holds, including for text already on
screen. To wait for what an input brings, and not match the screen it was sent
to, pass that input's `before` as `after`: a match then counts only if it is on
a row whose text appeared after that revision (or, for `status`, if that status
changed after it). Old text stays old when something else on the screen changes,
when it scrolls, and when a full-screen program redraws it a few rows away along
with the rows around it. Text that went away and came back is new; text redrawn
identically in one step was never seen to change, so it isn't. `after` may be
any past revision, kept or not.
`stable` measures from the later of the last change and the wait's
start. A wait ends with `timeout` (the message names the pattern and quotes the
last screen) or `exited` when the program ends first.

## Error codes

`timeout`, `exited`, `bad_request`, `unknown_key`, `rev_expired`, `read_only`,
`mouse_off`, `internal`.

## Artifacts (the session directory)

The session directory is created 0700 and every file in it 0600: the cast and
the control log hold every keystroke, including passwords typed at a prompt
that doesn't echo. Exported tapes are written 0600 too.

```
session.json     session id, program, size, theme, start, end, exit, signal
session.cast     asciicast v3: output ("o"), input ("i"), markers ("m")
control.jsonl    every request and response: t, conn, id, op, args, ok, error,
                 rev_before, rev_after, and for input ops screen_before
                 and screen_after
keyframes/       NNNNNN.json and NNNNNN.ansi, periodic (--keyframe-every) and on demand
keyframes/images/<sha256>.png   each image once
shots/           screenshots taken without a path
```

## Images in text

Kitty images placed with Unicode placeholders (U+10EEEE cells) are pictures,
not text: `screen`, `wait --text`, `diff`, keyframes and tape export see those
cells as blank, and so do tape mode's text waits and `.txt` outputs, so an
exported tape's waits match on replay. With `cells`, their runs
carry `"image": <id>` (default style), and `images` lists each one as
`virtual`. A placeholder naming an image that doesn't exist shows nothing and
reads as a plain blank, with no id. Screenshots show the pixels.

An app that draws its page as an image therefore looks blank as text. `screen`
counts the images on screen in `images`, `ctl screen` mentions them on stderr
(stdout has the text alone), and a `wait` that fails says so after the last screen.

## Keyframes

A keyframe is a self-contained snapshot that doesn't depend on the terminal
engine:

```json
{"v":1,"rev":812,"t":12.48,"cols":120,"rows":36,
 "cursor":{"row":3,"col":10,"visible":true},"title":"app","alt_screen":true,
 "lines":["..."],
 "runs":[[{"col":0,"len":4,"text":"Goal","style":{"fg":{"idx":1},"bold":true}}]],
 "images":[{"id":7,"row":2,"col":40,"rows":12,"cols":30,"pixel_width":300,"pixel_height":240,"hash":"sha256:..."}],
 "status":[...]}
```

The cursor, runs, images and statuses have the shapes `screen`, `images` and
`status` answer with. Colors are as the program set them: `{"idx":N}` for a palette color,
`{"rgb":"#rrggbb"}` for a direct color, absent for the default, so a viewer can
apply its own theme. The `.ansi` file redraws the text and styles from scratch on
a terminal of the same size (no alternate screen, no images).

## Tape export

`export tape PATH` writes a VHS tape that replays an agent's session: it starts
the program from a hidden bash, on a blank screen so that no wait can match the
launch command, turns `key`, `type` and `paste` into key and `Type` commands,
waits after each for a line that input made appear, turns `wait text` into
`Wait+Screen`, `Wait+Line` or `Wait+Region` (`after` into `new`, counted in the
tape's input commands), `shot` into `Screenshot`, and leaves comments for what
tapes can't express (mouse, `wait stable`, a region outside the starting size).
Human (`--interactive`) sessions aren't exported.
