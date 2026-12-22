package sandbox

import (
	_ "embed"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// sandboxExec is macOS's program that runs a command under a sandbox profile. Apple marks it as
// deprecated, but ships it and uses the same mechanism for its own programs.
const sandboxExec = "/usr/bin/sandbox-exec"

// profile denies everything, then allows what a lab needs. Folders come in as parameters, never pasted
// into the text, so a folder name can't change the rules.
//
//go:embed urumi.sb
var profile string

func available() error {
	if _, err := os.Stat(sandboxExec); err != nil {
		return fmt.Errorf("%s is missing, so commands can't be sandboxed on this Mac", sandboxExec)
	}
	return nil
}

// Rules for what the person agreed to beyond the defaults. Paths are parameters here too.
const (
	// Look up names through mDNSResponder, and connect anywhere by address. Unix sockets stay closed.
	internetRules = `
(allow network-outbound (remote ip "*:*"))
(allow network-outbound (literal "/private/var/run/mDNSResponder"))
(allow mach-lookup (global-name "com.apple.dnssd.service"))
`
	dockerRules = `
(allow network-outbound (remote unix-socket (path-literal (param "DOCKER_SOCK"))))
(allow file-read* file-write* (literal (param "DOCKER_SOCK")))
`
)

// hiddenMark is where the rules for Urumi's own data go in the profile.
const hiddenMark = ";HIDDEN"

func wrapArgv(r resolved, argv []string) ([]string, error) {
	var params []string
	var hidden strings.Builder
	for i, path := range r.Hidden {
		name := "HIDDEN_" + strconv.Itoa(i)
		fmt.Fprintf(&hidden, "(require-not (subpath (param %q)))\n", name)
		params = append(params, "-D", name+"="+path)
	}
	text := strings.Replace(profile, hiddenMark, hidden.String(), 1)
	if r.Allow.Internet {
		text += internetRules
	}
	if r.DockerSocket != "" {
		text += dockerRules
		params = append(params, "-D", "DOCKER_SOCK="+r.DockerSocket)
	}
	var reads strings.Builder
	for i, path := range r.Read {
		name := "READ_" + strconv.Itoa(i)
		fmt.Fprintf(&reads, "(allow file-read* (subpath (param %q)))\n", name)
		params = append(params, "-D", name+"="+path)
	}
	text += reads.String()
	if r.Work != "" {
		text += "(allow file-read* file-write* (subpath (param \"WORK\")))\n" +
			"(allow network-bind network-inbound (local unix-socket (subpath (param \"WORK\"))))\n" +
			"(allow network-outbound (remote unix-socket (subpath (param \"WORK\"))))\n"
		params = append(params, "-D", "WORK="+r.Work)
	}
	out := []string{
		sandboxExec, "-p", text,
		"-D", "WORKSPACE=" + r.Workspace,
		"-D", "SESSION_HOME=" + r.Home,
		"-D", "SESSION_TMP=" + r.Tmp,
		"-D", "PACK=" + r.PackDir,
		"-D", "HOME=" + r.RealHome,
	}
	out = append(out, params...)
	return append(out, argv...), nil
}

// hiddenRoots are the folders the profile doesn't let commands read. Keep it in step with urumi.sb.
func hiddenRoots(r resolved) []string {
	return append([]string{r.RealHome, "/Users", "/Volumes", "/private/var/folders", "/private/tmp", "/private/var/tmp"}, r.Hidden...)
}
