---
title: "Driving a program live"
weight: 55
---

# Driving a program live

`ntrecord live` runs a program with a control socket, and `ntrecord ctl` drives
it: press keys, type, read the screen, wait for something to appear, take
screenshots. It's how an agent or a test *uses* a terminal app step by step,
and everything it does is recorded.

```sh
ntrecord live --info /tmp/s.json --dir ./session -- ./my-tui &
ntrecord ctl --info /tmp/s.json wait --text 'Ready'
ntrecord ctl --info /tmp/s.json key Down Enter
ntrecord ctl --info /tmp/s.json screen
ntrecord ctl --info /tmp/s.json stop
```

The session directory holds a `.cast` of everything shown and typed, a log of
every request, and keyframes (snapshots of the screen). `ntrecord ctl export
tape replay.tape` turns an agent's session into a tape you can replay and
check.

With `--interactive`, a person drives from their own terminal and the socket
only observes, so a person's path can be recorded and compared with an agent's.

The protocol, for programs that speak it directly, is in
[docs/live.md](https://github.com/NimbleTerminal/ntrecord/blob/main/docs/live.md).
