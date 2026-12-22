package live

import (
	"net"

	"golang.org/x/sys/unix"
)

// peerGone reports whether the other end of a Unix socket has closed it. A
// peer that only shut its sending side can still read: polling for write
// tells the two apart, since only a full close hangs up that direction.
func peerGone(conn net.Conn) bool {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return true
	}
	rc, err := uc.SyscallConn()
	if err != nil {
		return true
	}
	gone := false
	err = rc.Control(func(fd uintptr) {
		p := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLOUT}}
		n, e := unix.Poll(p, 0)
		gone = e == nil && n > 0 && p[0].Revents&(unix.POLLHUP|unix.POLLERR|unix.POLLNVAL) != 0
	})
	return err != nil || gone
}
