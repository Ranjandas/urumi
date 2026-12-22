package packmgr

import (
	"bufio"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type netrcEntry struct {
	machine  string
	isDef    bool
	login    string
	password string
}

// lookupNetrc returns the login and password for host from $NETRC or ~/.netrc (and ~/_netrc on Windows).
func lookupNetrc(host string) (login, password string, ok bool) {
	if host == "" {
		return "", "", false
	}
	path := netrcPath()
	if path == "" {
		return "", "", false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", "", false
	}
	return matchNetrc(parseNetrc(string(raw)), host)
}

func netrcPath() string {
	if p := strings.TrimSpace(os.Getenv("NETRC")); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	p := filepath.Join(home, ".netrc")
	if _, err := os.Stat(p); err == nil {
		return p
	}
	if runtime.GOOS == "windows" {
		alt := filepath.Join(home, "_netrc")
		if _, err := os.Stat(alt); err == nil {
			return alt
		}
	}
	return ""
}

func matchNetrc(entries []netrcEntry, host string) (string, string, bool) {
	var def *netrcEntry
	for i := range entries {
		e := &entries[i]
		if e.isDef {
			if def == nil {
				def = e
			}
			continue
		}
		if strings.EqualFold(e.machine, host) {
			if e.login != "" || e.password != "" {
				return e.login, e.password, true
			}
			return "", "", false
		}
	}
	if def != nil && (def.login != "" || def.password != "") {
		return def.login, def.password, true
	}
	return "", "", false
}

func parseNetrc(content string) []netrcEntry {
	var entries []netrcEntry
	var cur *netrcEntry
	inMacro := false

	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		line := scanner.Text()
		if inMacro {
			if strings.TrimSpace(line) == "" {
				inMacro = false
			}
			continue
		}
		tokens := tokenizeNetrcLine(line)
		for i := 0; i < len(tokens); i++ {
			switch tokens[i] {
			case "machine":
				if i+1 < len(tokens) {
					entries = append(entries, netrcEntry{machine: tokens[i+1]})
					cur = &entries[len(entries)-1]
					i++
				}
			case "default":
				entries = append(entries, netrcEntry{isDef: true})
				cur = &entries[len(entries)-1]
			case "login":
				if i+1 < len(tokens) {
					if cur != nil {
						cur.login = tokens[i+1]
					}
					i++
				}
			case "password":
				if i+1 < len(tokens) {
					if cur != nil {
						cur.password = tokens[i+1]
					}
					i++
				}
			case "account":
				if i+1 < len(tokens) {
					i++
				}
			case "macdef":
				inMacro = true
				i = len(tokens)
			}
		}
	}
	return entries
}

func tokenizeNetrcLine(line string) []string {
	var tokens []string
	var buf strings.Builder
	inToken := false
	inQuote := false
	escaped := false

	for i := 0; i < len(line); i++ {
		c := line[i]
		if escaped {
			buf.WriteByte(c)
			escaped = false
			inToken = true
			continue
		}
		if inQuote {
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				inQuote = false
				continue
			}
			buf.WriteByte(c)
			continue
		}
		if c == '#' && !inToken {
			break
		}
		if c == '"' {
			inQuote = true
			inToken = true
			continue
		}
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			if inToken {
				tokens = append(tokens, buf.String())
				buf.Reset()
				inToken = false
			}
			continue
		}
		buf.WriteByte(c)
		inToken = true
	}
	if inToken {
		tokens = append(tokens, buf.String())
	}
	return tokens
}
