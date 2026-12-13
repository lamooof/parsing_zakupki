package eis

import (
	"net"
	"syscall"

	"golang.org/x/sys/unix"
)

func init() {
	bindInterface = func(d *net.Dialer, name string) {
		d.Control = func(_, _ string, c syscall.RawConn) error {
			var err error
			if e := c.Control(func(fd uintptr) { err = unix.BindToDevice(int(fd), name) }); e != nil {
				return e
			}
			return err
		}
	}
}
