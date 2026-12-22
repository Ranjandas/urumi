package shellquote

import "strings"

// Quote returns s wrapped in POSIX single quotes with embedded single quotes escaped.
func Quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}
