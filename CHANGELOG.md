# `ntrecord` CHANGELOG

## `v0.5.0` (2027-01-01)

### Added

- `ntrecord live` runs a program with a local control socket, and `ntrecord ctl`
  drives it: keys, typing, paste, mouse, the screen as text or styled cells,
  screenshots, Kitty image placements, program status, and waits for text, a
  quiet screen, a status or exit. Every session is recorded (a cast with input
  and markers, a log of every request, and keyframes) and can be exported as a
  tape. `--interactive` records a person driving instead. Every revision's
  screen is kept as made (`screen --rev`), and `events --frames` streams each
  one. Session files are private (0600). Kitty images shown through Unicode
  placeholders read as blank cells and are listed by `images`; tape waits and
  `.txt` outputs read them as blank too. `ctl resize`
  resizes the terminal; `--interactive` sessions take and follow your
  terminal's size. `ctl scrollback` reads the history above the screen.
  Input ops take `--settle D` (and `ntrecord live --settle D`), the longest to
  wait for the screen to settle; `0s` answers at once.
  Request ids may be numbers or strings and are echoed as sent.
  `--detach` runs the session in the background and returns once `ctl` can drive
  it. A session ends 30s after its program exits; `--linger D` changes that, and
  `--linger forever` serves until a `stop`. `ctl` refuses flags and arguments an
  op doesn't take, takes text that starts with dashes after `--`, and gives up
  on a socket that never answers. Input ops answer with `before`, the revision
  before the input, and `wait --after REV` matches only what is new since. A program
  ended by signal N reports exit 128+N and the signal's name.
- `ntrecord ctl screen` notes on stderr when images are on screen, which its text
  can't show; `screen` counts them (`images`), and a `wait` that times out
  mentions them.
- Tapes: `Wait+Region ROW,COL[,ROWS[,COLS]] /regex/` waits for text in one part
  of the screen, and `new` before a pattern (`Wait+Screen new /regex/`) leaves out
  text from before the last input. Exported tapes use them for `wait --region` and
  `wait --after`.
- `render`: `Cells`, `Cursor`, `Title`, `AltScreen`, `Placements`,
  `PlacementImage`, `VisibleState`, `VisibleHash`, `Mouse`, `Resize`, `ScrollbackLen` and `Scrollback`.
- `asciicast`: `Writer.Input`, `Writer.Marker` and `Writer.Resize`.
- `live`: the control plane's protocol and a Go client (`Dial`, `DialInfo`,
  a method per op, `Events`), with no cgo. `ntrecord ctl --info` now waits
  for a session that is starting.

### Changed

- Every release archive, and `checksums.txt`, has a signed build provenance
  attestation. Check one with
  `gh attestation verify ARCHIVE --repo NimbleTerminal/ntrecord`.
- Release binaries are built with Go 1.27.5 instead of 1.26.0. Building from source
  and importing the Go packages still need only Go 1.26.
- Update the terminal engine to `libghostty-vt` 1.1.0, which fixes a crash after a
  program prints many hyperlinks and then inserts, deletes or scrolls lines.

### Fixed

- A tiny PNG that declares a huge picture no longer takes gigabytes of memory to
  record, render or play: a picture over the 64 MiB image limit, which was never
  shown, is now refused before it is decoded.
- File names, patterns and other text from a tape can no longer send escape
  sequences to your terminal through ntrecord's messages. Control characters in
  them are shown as `\x1b`.

### Development

- A release stops when its macOS program cannot be signed and notarized.
- Update Zig to 0.17.1, pkgconf to 3.0.12, and in CI Task to 3.55.0, GoReleaser to
  2.20.7 and Hugo to 0.172.2.

## `v0.4.0` (2026-12-13)

### Added

- Press Ctrl-C twice within one second during a live terminal recording to stop
  and save it. A single Ctrl-C still interrupts the recorded program.

### Changed

- Update the terminal engine to a newer `libghostty-vt` 1.0 build. A Kitty image
  replaced by a chunked upload stays on screen until the new image is complete,
  and the embedded `xterm-ghostty` terminfo description now reads "Ghostty
  terminal emulator".
- Recordings no longer hold the previous frame for up to 250 ms when an image
  disappears; libghostty now covers chunked replacements itself.

### Removed

- `render.Renderer.CaptureFrameAt` and `CaptureFrameAfter`. Use `FrameAt` and
  `FrameAfter`.

### Development

- Update `golang.org/x/image`, `golang.org/x/sys`, `golang.org/x/term`, and
  `golang.org/x/text`.

## `v0.3.0` (2026-11-07)

### Changed

- Update the terminal engine and Go binding to `libghostty-vt` 1.0, including
  single-call cell grapheme and Kitty image queries and C-allocated key event
  text.

### Development

- Add fuzz targets for `asciicast`, `internal/tape`, `internal/theme`,
  `gifencode`, and `render` (`task fuzz`, `task fuzz:render`).
- Native `libghostty-vt` pkg-config files now install under `lib/pkgconfig`
  instead of `share/pkgconfig`.
- Update the Go typesetting test-data dependency, GoReleaser 2.20.0, and Hugo
  0.169.0 in CI.

## `v0.2.1` (2026-10-29)

### Security

- Update the terminal engine to Ghostty 1.4.0, including upstream fixes for
  malicious Kitty graphics commands and scrollback memory corruption.
  See the [Ghostty 1.4.0 security notes](https://ghostty.org/docs/install/release-notes/1-4-0#security).

### Fixed

- The Homebrew cask uses the current macOS requirement syntax, avoiding a
  deprecation warning during Homebrew upgrades.
- `ntrecord skill install` prints each path once on a terminal; the bare paths
  go to stdout only when it is redirected, for scripts.

### Changed

- OSC 7501 capability replies now advertise supported status states and kinds.
- Update Go image, system, terminal, and text dependencies.

### Development

- Native builds now use the pinned Zig 0.17.0 toolchain.

## `v0.2.0` (2026-10-17)

### New

- `ntrecord skill show` prints the agent skill built into the binary.
  `ntrecord skill install [FOLDER]` installs it for Claude Code, Kimi Code, and
  the shared `~/.agents/skills` folder, or under FOLDER alone. Run it again
  after an upgrade to refresh the skill.

### Changed

- The recorded program no longer inherits `NO_COLOR`, so colors are recorded
  even when your shell sets it. `ntrecord doctor` no longer warns about it.
- When a recording ends, background jobs the shell started end with it.
- A key the tape types after the program has exited now fails the tape instead
  of being dropped.
- Deterministic mode holds synchronized updates and Kitty image replacements on
  the recorded clock, as realtime does on the wall clock. `Hide` records the
  screen it closes on if it changed since the last frame.
- `ntrecord render` holds a cast's last frame for a full frame period, so a
  change near the end of a cast is no longer dropped.

### Fixed

- Underlines no longer paint into the row below at small font sizes or line
  heights.
- A font family's Bold face is chosen over Semibold or ExtraBold, and Regular
  over Light or Medium.
- A long `Sleep` in deterministic mode no longer times out a healthy FFmpeg.
- A slow-starting FFmpeg keeps the video when a recording is cancelled.
- Ctrl-C ends a recording even while the terminal it forwards to is blocked.
- Output already read from the program is no longer lost when a step or the
  end of the tape hits its time limit.
- `Wait` and `WaitPattern` start a regular expression only as a command or
  setting, so `Type WaitPattern /usr/bin/env` types what it says.
- `Ctrl+@` accepts a timing, as in `Ctrl+@100ms`.
- `ntrecord validate --help` and `ntrecord doctor --help` print help.
- Escape in `ntrecord play` no longer swallows the next key.
- The asciicast writer rejects a timestamp earlier than output it is still
  holding.
- `ntrecord skill install` replaces a broken link at the skill folder, keeps a
  link to a real folder, treats `auto` as a folder name, and refuses `~` when
  no home folder is set.

### Development

- `task build` writes `./ntrecord` instead of `bin/ntrecord`.
- `AGENTS.md` describes the repository for coding agents.
