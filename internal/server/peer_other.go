//go:build !linux

package server

import "net/http"

// fromAnotherUser is needed only on Linux. On macOS the browser gets the sign-in code without it being in
// any program's arguments, and on Windows users can't see the arguments of each other's programs.
func fromAnotherUser(*http.Request) bool { return false }
