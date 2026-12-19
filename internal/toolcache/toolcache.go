// Package toolcache downloads the programs a lab needs, checks them, and keeps them for every session.
//
// Urumi downloads a tool itself, outside the sandbox, so pack scripts still can't download anything. The
// file must match the SHA-256 the pack declares, and archives are unpacked with no links, no paths that
// leave the folder, and fixed limits on size and number of files. Each file is kept in a folder named
// after its SHA-256, so one pack can't replace another pack's copy, and the folder is read-only once
// complete. Sandboxed commands may read and run it, but not change it.
package toolcache

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Ranjandas/urumi/pkg/schema"
)

// Limits, fixed in code. Urumi has no settings, and these are generous enough for large tools such as
// Gopherstack, which is about 120 MB to download and 380 MB unpacked.
const (
	// MaxDownload is the largest file Urumi downloads.
	MaxDownload int64 = 1 << 30
	// MaxUnpacked is the most an archive may unpack to.
	MaxUnpacked int64 = 2 << 30
	// MaxFiles is the most files and folders an archive may hold.
	MaxFiles = 10000
)

// The limits in force. Tests lower them.
var (
	maxUnpacked = MaxUnpacked
	maxFiles    = MaxFiles
)

// Cache keeps downloaded tools in Dir, one folder per file's SHA-256.
type Cache struct {
	Dir string
	// Client downloads files. Nil means a client that follows only https:// redirects.
	Client *http.Client
}

// New returns the cache in dir.
func New(dir string) *Cache {
	return &Cache{Dir: dir}
}

// Platform is this computer's platform, as tools' files are keyed: os/arch.
func Platform() string {
	return runtime.GOOS + "/" + runtime.GOARCH
}

// ProgramName is the program's file name on this computer: name, with .exe on Windows.
func ProgramName(name string) string {
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(name), ".exe") {
		return name + ".exe"
	}
	return name
}

// folder is where the file with this SHA-256 is unpacked.
func (c *Cache) folder(sha string) string {
	return filepath.Join(c.Dir, sha)
}

// Lookup returns the folder to put first on PATH for the tool, if its file is already in the cache.
func (c *Cache) Lookup(name string, f schema.ToolFile) (string, bool) {
	if !validSHA(f.SHA256) {
		return "", false
	}
	dir, err := binDir(c.folder(f.SHA256), name, f)
	if err != nil {
		return "", false
	}
	if _, err := os.Stat(filepath.Join(dir, ProgramName(name))); err != nil {
		return "", false
	}
	return dir, true
}

// Progress is told how much of a download has arrived, out of total.
type Progress func(done, total int64)

// Fetch makes sure the tool's file is in the cache, downloading and unpacking it if it isn't, and
// returns the folder to put first on PATH. progress may be nil.
func (c *Cache) Fetch(ctx context.Context, name string, f schema.ToolFile, progress Progress) (string, error) {
	if err := checkFile(f); err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	unlock := lockSHA(f.SHA256)
	defer unlock()
	if dir, ok := c.Lookup(name, f); ok {
		return dir, nil
	}
	final := c.folder(f.SHA256)
	if _, err := os.Stat(final); err == nil {
		// The file is here, but not as this tool: an archive another pack uses with another path.
		return c.addProgram(final, name, f)
	}
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return "", err
	}
	work, err := os.MkdirTemp(c.Dir, ".download-")
	if err != nil {
		return "", err
	}
	defer removeAll(work)

	download := filepath.Join(work, "download")
	if err := c.download(ctx, f, download, progress); err != nil {
		return "", fmt.Errorf("download %s from %s: %w", name, hostOf(f.URL), err)
	}
	unpacked := filepath.Join(work, f.SHA256)
	if err := os.Mkdir(unpacked, 0o700); err != nil {
		return "", err
	}
	if err := unpack(download, unpacked, name, f); err != nil {
		return "", fmt.Errorf("unpack %s: %w", name, err)
	}
	if _, err := binDir(unpacked, name, f); err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	// Rename first: moving a folder needs write access to it on some systems.
	if err := os.Rename(unpacked, final); err != nil {
		return "", fmt.Errorf("keep %s: %w", name, err)
	}
	if err := makeReadOnly(final); err != nil {
		_ = removeAll(final)
		return "", err
	}
	dir, ok := c.Lookup(name, f)
	if !ok {
		return "", fmt.Errorf("%s: the program is missing after unpacking", name)
	}
	return dir, nil
}

// addProgram makes the tool's program available from an archive already in the cache, unpacked for
// another tool whose program had another path.
func (c *Cache) addProgram(final, name string, f schema.ToolFile) (string, error) {
	if ArchiveKind(f.URL) == "" {
		return "", fmt.Errorf("%s: the cache folder %s has another program", name, final)
	}
	prog := filepath.Join(final, "files", filepath.FromSlash(programPath(name, f)))
	if fi, err := os.Lstat(prog); err != nil || !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s: the archive has no file %s", name, programPath(name, f))
	}
	bin := filepath.Join(final, "bin")
	_ = os.Chmod(final, 0o700)
	defer os.Chmod(final, 0o555)
	if err := os.MkdirAll(bin, 0o700); err != nil {
		return "", err
	}
	_ = os.Chmod(bin, 0o700)
	defer os.Chmod(bin, 0o555)
	if err := linkOrCopy(prog, filepath.Join(bin, ProgramName(name))); err != nil {
		return "", err
	}
	dir, ok := c.Lookup(name, f)
	if !ok {
		return "", fmt.Errorf("%s: the program is missing", name)
	}
	return dir, nil
}

// binDir is the folder in an unpacked file's folder that holds the program as name. A plain program
// is kept as files/<name>. In an archive, if the program already has the tool's name, its own folder is
// used, so that it finds any files next to it; otherwise it is linked as bin/<name>.
func binDir(folder, name string, f schema.ToolFile) (string, error) {
	files := filepath.Join(folder, "files")
	if ArchiveKind(f.URL) == "" {
		return files, nil
	}
	rel := programPath(name, f)
	if path.Base(rel) == ProgramName(name) {
		return filepath.Join(files, filepath.FromSlash(path.Dir(rel))), nil
	}
	return filepath.Join(folder, "bin"), nil
}

// programPath is the program's path in its archive.
func programPath(name string, f schema.ToolFile) string {
	if f.Path != "" {
		return path.Clean(f.Path)
	}
	return ProgramName(name)
}

func (c *Cache) client() *http.Client {
	if c.Client != nil {
		return c.Client
	}
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			TLSHandshakeTimeout:   30 * time.Second,
			ResponseHeaderTimeout: 60 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme != "https" {
				return fmt.Errorf("refused a redirect to %s, which isn't https", req.URL.Redacted())
			}
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			return nil
		},
	}
}

// download saves the file to dst. It stops at the declared size, and fails if the size or the SHA-256
// differ from the pack's.
func (c *Cache) download(ctx context.Context, f schema.ToolFile, dst string, progress Progress) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.URL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "urumi")
	resp, err := c.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the server answered %s", resp.Status)
	}
	if resp.ContentLength > 0 && resp.ContentLength != f.Size {
		return fmt.Errorf("the file is %d bytes, but the pack says %d", resp.ContentLength, f.Size)
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	h := sha256.New()
	// Read one byte past the declared size, to notice a file that is larger.
	body := io.LimitReader(resp.Body, f.Size+1)
	buf := make([]byte, 256<<10)
	var done int64
	for {
		n, rerr := body.Read(buf)
		if n > 0 {
			done += int64(n)
			if done > f.Size {
				return fmt.Errorf("the file is larger than the %d bytes the pack says", f.Size)
			}
			if _, err := out.Write(buf[:n]); err != nil {
				return err
			}
			h.Write(buf[:n])
			if progress != nil {
				progress(done, f.Size)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	if done != f.Size {
		return fmt.Errorf("the file is %d bytes, but the pack says %d", done, f.Size)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != f.SHA256 {
		return fmt.Errorf("its SHA-256 is %s, but the pack says %s, so it was not used", got, f.SHA256)
	}
	return out.Close()
}

// unpack puts the downloaded file in dst/files: the program itself, or the archive's files.
func unpack(src, dst, name string, f schema.ToolFile) error {
	files := filepath.Join(dst, "files")
	if err := os.Mkdir(files, 0o700); err != nil {
		return err
	}
	var err error
	switch ArchiveKind(f.URL) {
	case "tar.gz":
		err = unpackTarGz(src, files)
	case "zip":
		err = unpackZip(src, files)
	default:
		return copyFile(src, filepath.Join(files, ProgramName(name)), 0o755)
	}
	if err != nil {
		return err
	}
	rel := programPath(name, f)
	prog := filepath.Join(files, filepath.FromSlash(rel))
	fi, err := os.Lstat(prog)
	if err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("the archive has no file %s; set path to the program inside it", rel)
	}
	if err := os.Chmod(prog, 0o755); err != nil {
		return err
	}
	if path.Base(rel) != ProgramName(name) {
		bin := filepath.Join(dst, "bin")
		if err := os.Mkdir(bin, 0o700); err != nil {
			return err
		}
		return linkOrCopy(prog, filepath.Join(bin, ProgramName(name)))
	}
	return nil
}

// limits counts what an archive unpacks to.
type limits struct {
	files int
	bytes int64
}

func (l *limits) add() error {
	l.files++
	if l.files > maxFiles {
		return fmt.Errorf("the archive has more than %d files", maxFiles)
	}
	return nil
}

// target returns where an archive entry goes in dst, or an error if its name is unsafe.
func target(dst, name string) (string, error) {
	if name == "" || strings.Contains(name, `\`) || strings.ContainsRune(name, 0) {
		return "", fmt.Errorf("the archive has an entry with an unsafe name %q", name)
	}
	clean := path.Clean(strings.TrimPrefix(name, "./"))
	if path.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../") || (len(clean) > 1 && clean[1] == ':') {
		return "", fmt.Errorf("the archive has an entry %q outside its folder", name)
	}
	if clean == "." {
		return dst, nil
	}
	return filepath.Join(dst, filepath.FromSlash(clean)), nil
}

func unpackTarGz(src, dst string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var lim limits
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch hdr.Typeflag {
		case tar.TypeXGlobalHeader, tar.TypeXHeader:
			continue
		}
		if err := lim.add(); err != nil {
			return err
		}
		to, err := target(dst, hdr.Name)
		if err != nil {
			return err
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(to, 0o700); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := writeEntry(to, tr, hdr.FileInfo().Mode(), &lim); err != nil {
				return err
			}
		case tar.TypeSymlink, tar.TypeLink:
			return fmt.Errorf("the archive has a link, %s, and Urumi doesn't unpack links", hdr.Name)
		default:
			return fmt.Errorf("the archive has %s, which isn't a file or folder", hdr.Name)
		}
	}
}

func unpackZip(src, dst string) error {
	zr, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer zr.Close()
	var lim limits
	for _, zf := range zr.File {
		if err := lim.add(); err != nil {
			return err
		}
		to, err := target(dst, zf.Name)
		if err != nil {
			return err
		}
		mode := zf.Mode()
		switch {
		case mode.IsDir():
			if err := os.MkdirAll(to, 0o700); err != nil {
				return err
			}
		case mode&fs.ModeSymlink != 0:
			return fmt.Errorf("the archive has a link, %s, and Urumi doesn't unpack links", zf.Name)
		case mode.IsRegular():
			rc, err := zf.Open()
			if err != nil {
				return err
			}
			err = writeEntry(to, rc, mode, &lim)
			rc.Close()
			if err != nil {
				return err
			}
		default:
			return fmt.Errorf("the archive has %s, which isn't a file or folder", zf.Name)
		}
	}
	return nil
}

// writeEntry writes one file of an archive, counting what it writes against MaxUnpacked. Sizes in an
// archive's headers can lie, so it counts the bytes themselves.
func writeEntry(to string, r io.Reader, mode fs.FileMode, lim *limits) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	perm := fs.FileMode(0o644)
	if mode&0o111 != 0 {
		perm = 0o755
	}
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("the archive has %s twice", filepath.Base(to))
		}
		return err
	}
	defer out.Close()
	room := maxUnpacked - lim.bytes
	n, err := io.Copy(out, io.LimitReader(r, room+1))
	lim.bytes += n
	if err != nil {
		return err
	}
	if lim.bytes > maxUnpacked {
		return fmt.Errorf("the archive unpacks to more than %d MB", maxUnpacked>>20)
	}
	return out.Close()
}

func copyFile(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Close()
}

func linkOrCopy(src, dst string) error {
	if err := os.Link(src, dst); err == nil {
		return nil
	}
	return copyFile(src, dst, 0o755)
}

// makeReadOnly takes away write access to everything under dir, so that nothing changes a tool after
// its SHA-256 was checked.
func makeReadOnly(dir string) error {
	var dirs []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			dirs = append(dirs, p)
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		return os.Chmod(p, fi.Mode().Perm()&^0o222)
	})
	if err != nil {
		return err
	}
	// Folders last, deepest first, so that their files can still be changed above.
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := os.Chmod(dirs[i], 0o555); err != nil {
			return err
		}
	}
	return nil
}

// removeAll removes dir even if makeReadOnly took away write access to it.
func removeAll(dir string) error {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	return os.RemoveAll(dir)
}

// Entry is one file in the cache.
type Entry struct {
	SHA256 string `json:"sha256"`
	Dir    string `json:"dir"`
	Bytes  int64  `json:"bytes"`
}

// List returns the files in the cache, with how much space each takes.
func (c *Cache) List() ([]Entry, error) {
	des, err := os.ReadDir(c.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, de := range des {
		if !de.IsDir() || !validSHA(de.Name()) {
			continue
		}
		e := Entry{SHA256: de.Name(), Dir: filepath.Join(c.Dir, de.Name())}
		_ = filepath.WalkDir(e.Dir, func(_ string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				if fi, err := d.Info(); err == nil {
					e.Bytes += fi.Size()
				}
			}
			return nil
		})
		out = append(out, e)
	}
	return out, nil
}

// Remove deletes the file with this SHA-256 from the cache.
func (c *Cache) Remove(sha string) error {
	if !validSHA(sha) {
		return fmt.Errorf("%q is not a SHA-256", sha)
	}
	unlock := lockSHA(sha)
	defer unlock()
	return removeAll(c.folder(sha))
}

// ArchiveKind is "tar.gz" or "zip" when the file at rawURL is an archive Urumi unpacks, or "" when the
// file is the program itself.
func ArchiveKind(rawURL string) string {
	p := rawURL
	if u, err := url.Parse(rawURL); err == nil {
		p = u.Path
	}
	p = strings.ToLower(p)
	switch {
	case strings.HasSuffix(p, ".tar.gz"), strings.HasSuffix(p, ".tgz"):
		return "tar.gz"
	case strings.HasSuffix(p, ".zip"):
		return "zip"
	}
	return ""
}

func hostOf(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		return u.Host
	}
	return rawURL
}

// Host is the server a file downloads from, for people to read.
func Host(f schema.ToolFile) string {
	return hostOf(f.URL)
}

func validSHA(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil && strings.ToLower(s) == s
}

// checkFile refuses a file the pack didn't describe well enough to check, even if validation was
// skipped.
func checkFile(f schema.ToolFile) error {
	u, err := url.Parse(f.URL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return errors.New("the download address must start with https://")
	}
	if !validSHA(f.SHA256) {
		return errors.New("the pack gives no valid SHA-256 for the file")
	}
	if f.Size <= 0 || f.Size > MaxDownload {
		return fmt.Errorf("the file must be between 1 byte and %d MB", MaxDownload>>20)
	}
	return nil
}

var (
	locksMu sync.Mutex
	locks   = map[string]*sync.Mutex{}
)

// lockSHA keeps two sessions in this process from fetching the same file at once.
func lockSHA(sha string) func() {
	locksMu.Lock()
	m, ok := locks[sha]
	if !ok {
		m = &sync.Mutex{}
		locks[sha] = m
	}
	locksMu.Unlock()
	m.Lock()
	return m.Unlock
}

// FormatSize is a size for people to read, such as 26 MB.
func FormatSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 10<<20:
		return fmt.Sprintf("%d MB", (n+(1<<19))>>20)
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", (n+(1<<9))>>10)
	}
	return fmt.Sprintf("%d bytes", n)
}
