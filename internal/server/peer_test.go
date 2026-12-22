package server

import (
	"net/netip"
	"strings"
	"testing"
)

func TestSocketOwner(t *testing.T) {
	const table = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 1 1
   1: 0100007F:1F90 0100007F:C350 01 00000000:00000000 00:00000000 00000000  1000        0 2 1
   2: 0100007F:C350 0100007F:1F90 01 00000000:00000000 00:00000000 00000000  1001        0 3 1
   3: 0000000000000000FFFF00000100007F:C351 0000000000000000FFFF00000100007F:1F90 01 00000000:00000000 00:00000000 00000000  1002        0 4 1
   4: 00000000000000000000000001000000:C352 00000000000000000000000001000000:1F90 01 00000000:00000000 00:00000000 00000000  1003        0 5 1
`
	for _, tc := range []struct {
		client, server string
		uid            int
		found          bool
	}{
		{"127.0.0.1:50000", "127.0.0.1:8080", 1001, true},
		{"127.0.0.1:50001", "127.0.0.1:8080", 1002, true},
		{"[::1]:50002", "[::1]:8080", 1003, true},
		{"127.0.0.1:50003", "127.0.0.1:8080", 0, false},
		{"127.0.0.1:50000", "127.0.0.1:8081", 0, false},
	} {
		uid, found := socketOwner(strings.NewReader(table), netip.MustParseAddrPort(tc.client), netip.MustParseAddrPort(tc.server))
		if uid != tc.uid || found != tc.found {
			t.Errorf("%s: got %d %v, want %d %v", tc.client, uid, found, tc.uid, tc.found)
		}
	}
}
