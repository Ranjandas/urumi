package packmgr

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"regexp"
	"strings"
)

var (
	// scpSource matches Git's short form for SSH, such as git@github.com:owner/repo.git.
	scpSource    = regexp.MustCompile(`^([A-Za-z0-9._-]+@)?[A-Za-z0-9.-]{2,}:[^:/\\]`)
	commitFormat = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
)

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// checkGitSource refuses sources that Git would fetch without encryption, and values that Git could
// read as options.
func checkGitSource(src, ref string) error {
	if strings.HasPrefix(src, "-") || strings.Contains(src, "::") {
		return fmt.Errorf("pack source %q is not valid", src)
	}
	if strings.HasPrefix(ref, "-") {
		return fmt.Errorf("ref %q is not valid", ref)
	}
	if !strings.Contains(src, "://") {
		return nil
	}
	u, err := url.Parse(src)
	if err != nil {
		return errors.New("the pack source is not a valid address")
	}
	switch strings.ToLower(u.Scheme) {
	case "https", "ssh", "file":
		return nil
	case "http", "git":
		if isLoopback(u.Hostname()) {
			return nil
		}
		return fmt.Errorf("refusing to get a pack over %s://, because others on the network could change it. Use https:// or SSH", u.Scheme)
	}
	return fmt.Errorf("%s:// is not supported for packs. Use https:// or SSH", u.Scheme)
}

// signIn returns the part of a Git address before the @ that holds sign-in details, or "". A user name in an
// SSH address isn't a secret. One in an https address can be, because some services take a token there.
func signIn(src string) string {
	scheme, rest, ok := strings.Cut(src, "://")
	if !ok {
		return ""
	}
	authority, _, _ := strings.Cut(rest, "/")
	i := strings.LastIndex(authority, "@")
	if i < 0 || strings.EqualFold(scheme, "ssh") && !strings.Contains(authority[:i], ":") {
		return ""
	}
	return authority[:i+1]
}

// checkNoSignIn refuses an address with sign-in details, because Urumi and Git would keep them on disk and
// pass them where others can see them. The error doesn't repeat them.
func checkNoSignIn(src string) error {
	if signIn(src) == "" {
		return nil
	}
	return errors.New("the pack source has sign-in details in it, and Urumi doesn't keep those. Remove the part before the @, and let git sign in with SSH or a credential helper")
}

// checkCatalogURL refuses catalogs that would be fetched without encryption.
func checkCatalogURL(u *url.URL) error {
	if u.Scheme == "https" || (u.Scheme == "http" && isLoopback(u.Hostname())) {
		return nil
	}
	return fmt.Errorf("refusing to get a catalog over %s://, because others on the network could change it. Use https://", u.Scheme)
}

// isRemoteCatalog reports whether a catalog comes from another computer.
func isRemoteCatalog(catalogURL string) bool {
	u, err := url.Parse(catalogURL)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && !isLoopback(u.Hostname())
}

// checkCatalogEntrySource refuses entries of a remote catalog that point to this computer.
func checkCatalogEntrySource(catalogURL, source string) error {
	if !isRemoteCatalog(catalogURL) {
		return nil
	}
	base, _ := splitSourceRef(source)
	if u, err := url.Parse(base); err == nil && strings.Contains(base, "://") {
		if (u.Scheme == "https" || u.Scheme == "ssh") && !isLoopback(u.Hostname()) {
			return nil
		}
	} else if scpSource.MatchString(base) {
		return nil
	}
	return fmt.Errorf("the catalog points to %q, but a catalog from the internet may only use https:// and SSH addresses", source)
}

// sourceKey names where a pack comes from, without the ref or any sign-in details.
func sourceKey(src string) string {
	base, _ := splitSourceRef(src)
	if u, err := url.Parse(base); err == nil && strings.Contains(base, "://") {
		u.User = nil
		base = u.String()
	}
	return strings.TrimSuffix(strings.TrimSuffix(base, "/"), ".git")
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
