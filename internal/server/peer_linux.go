package server

import (
	"net"
	"net/http"
	"net/netip"
	"os"
)

// fromAnotherUser reports whether r comes from a program of another user of this computer. Linux browsers
// are started with the address to open as an argument, which every user can see in the process list, so the
// sign-in code in it must work only for the person who runs Urumi.
//
// A connection that isn't in the table comes from outside this system, such as a Windows browser with WSL,
// so it doesn't belong to another user here. Root can read Urumi's memory anyway, and forwards connections
// for some of these setups.
func fromAnotherUser(r *http.Request) bool {
	server, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if !ok {
		return false
	}
	client, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	own, err := netip.ParseAddrPort(server.String())
	if err != nil {
		return false
	}
	client = netip.AddrPortFrom(client.Addr().Unmap(), client.Port())
	own = netip.AddrPortFrom(own.Addr().Unmap(), own.Port())
	for _, table := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		f, err := os.Open(table)
		if err != nil {
			continue
		}
		uid, found := socketOwner(f, client, own)
		f.Close()
		if found {
			return uid != 0 && uid != os.Getuid()
		}
	}
	return false
}
