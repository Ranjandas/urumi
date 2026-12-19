package toolcache

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/pkg/schema"
)

// server serves files by path over HTTPS, as tools are.
type server struct {
	*httptest.Server
	files map[string][]byte
	hits  map[string]int
}

func newServer(t *testing.T) *server {
	t.Helper()
	s := &server{files: map[string][]byte{}, hits: map[string]int{}}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits[r.URL.Path]++
		b, ok := s.files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(s.Close)
	return s
}

// add serves b at p and returns the file as a pack would describe it.
func (s *server) add(p string, b []byte) schema.ToolFile {
	s.files[p] = b
	sum := sha256.Sum256(b)
	return schema.ToolFile{URL: s.URL + p, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(b))}
}

func newCache(t *testing.T, s *server) *Cache {
	t.Helper()
	c := New(filepath.Join(t.TempDir(), "tools"))
	c.Client = s.Client()
	t.Cleanup(func() { _ = removeAll(c.Dir) })
	return c
}

type entry struct {
	name, body string
	mode       int64
	link       string
	dir        bool
}

func tarGz(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Mode: e.mode, Size: int64(len(e.body)), Typeflag: tar.TypeReg}
		if hdr.Mode == 0 {
			hdr.Mode = 0o644
		}
		switch {
		case e.dir:
			hdr.Typeflag, hdr.Size, hdr.Mode = tar.TypeDir, 0, 0o755
		case e.link != "":
			hdr.Typeflag, hdr.Linkname, hdr.Size = tar.TypeSymlink, e.link, 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if hdr.Typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func zipOf(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		hdr := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		mode := os.FileMode(0o644)
		if e.mode != 0 {
			mode = os.FileMode(e.mode)
		}
		body := e.body
		if e.link != "" {
			mode, body = mode|os.ModeSymlink, e.link
		}
		hdr.SetMode(mode)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func readProgram(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, ProgramName(name)))
	if err != nil {
		t.Fatalf("the program isn't in %s: %v", dir, err)
	}
	return string(b)
}

func TestFetchKeepsAPlainProgram(t *testing.T) {
	s := newServer(t)
	c := newCache(t, s)
	f := s.add("/tool-linux", []byte("#!/bin/sh\necho 1.2.3\n"))

	if _, ok := c.Lookup("tool", f); ok {
		t.Fatal("Lookup found the tool before it was downloaded")
	}
	var last int64
	dir, err := c.Fetch(context.Background(), "tool", f, func(done, total int64) { last = done })
	if err != nil {
		t.Fatal(err)
	}
	if got := readProgram(t, dir, "tool"); !strings.Contains(got, "1.2.3") {
		t.Fatalf("program = %q", got)
	}
	if last != f.Size {
		t.Errorf("progress ended at %d of %d", last, f.Size)
	}
	if runtime.GOOS != "windows" {
		fi, _ := os.Stat(filepath.Join(dir, "tool"))
		if fi.Mode().Perm()&0o111 == 0 || fi.Mode().Perm()&0o222 != 0 {
			t.Errorf("the program's mode is %v, want runnable and read-only", fi.Mode().Perm())
		}
		if err := os.WriteFile(filepath.Join(dir, "other"), []byte("x"), 0o644); err == nil {
			t.Error("a file could be added to the tool's folder")
		}
	}
	// A second fetch uses the cache.
	if _, err := c.Fetch(context.Background(), "tool", f, nil); err != nil {
		t.Fatal(err)
	}
	if s.hits["/tool-linux"] != 1 {
		t.Errorf("downloaded %d times, want once", s.hits["/tool-linux"])
	}
	if got, ok := c.Lookup("tool", f); !ok || got != dir {
		t.Errorf("Lookup = %q, %v; want %q", got, ok, dir)
	}
}

func TestFetchUnpacksArchives(t *testing.T) {
	prog := ProgramName("tool")
	t.Run("tar.gz, program with the tool's name", func(t *testing.T) {
		s := newServer(t)
		c := newCache(t, s)
		f := s.add("/tool.tar.gz", tarGz(t, entry{name: "pkg/", dir: true}, entry{name: "pkg/" + prog, body: "tool", mode: 0o755}, entry{name: "pkg/README", body: "hi"}))
		f.Path = "pkg/" + prog
		dir, err := c.Fetch(context.Background(), "tool", f, nil)
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Base(dir) != "pkg" {
			t.Errorf("PATH folder = %s, want the program's own folder", dir)
		}
		readProgram(t, dir, "tool")
	})
	t.Run("tar.gz, program under another name", func(t *testing.T) {
		s := newServer(t)
		c := newCache(t, s)
		f := s.add("/tool.tgz", tarGz(t, entry{name: "tool_v1_linux", body: "tool"}))
		f.Path = "tool_v1_linux"
		dir, err := c.Fetch(context.Background(), "tool", f, nil)
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Base(dir) != "bin" {
			t.Errorf("PATH folder = %s, want bin", dir)
		}
		readProgram(t, dir, "tool")
	})
	t.Run("zip", func(t *testing.T) {
		s := newServer(t)
		c := newCache(t, s)
		f := s.add("/tool.zip", zipOf(t, entry{name: prog, body: "tool", mode: 0o755}))
		dir, err := c.Fetch(context.Background(), "tool", f, nil)
		if err != nil {
			t.Fatal(err)
		}
		readProgram(t, dir, "tool")
	})
	t.Run("one archive, two tools", func(t *testing.T) {
		s := newServer(t)
		c := newCache(t, s)
		f := s.add("/both.tar.gz", tarGz(t, entry{name: ProgramName("one"), body: "one"}, entry{name: ProgramName("two"), body: "two"}))
		one, err := c.Fetch(context.Background(), "one", f, nil)
		if err != nil {
			t.Fatal(err)
		}
		f2 := f
		f2.Path = "two"
		if runtime.GOOS == "windows" {
			f2.Path = "two.exe"
		}
		two, err := c.Fetch(context.Background(), "two", f2, nil)
		if err != nil {
			t.Fatal(err)
		}
		if readProgram(t, one, "one") != "one" || readProgram(t, two, "two") != "two" {
			t.Error("the tools got the wrong programs")
		}
		if s.hits["/both.tar.gz"] != 1 {
			t.Errorf("downloaded %d times, want once", s.hits["/both.tar.gz"])
		}
	})
}

func TestFetchRefuses(t *testing.T) {
	prog := ProgramName("tool")
	good := entry{name: prog, body: "tool", mode: 0o755}
	cases := []struct {
		name string
		file func(s *server) schema.ToolFile
		want string
	}{
		{"a file whose SHA-256 differs", func(s *server) schema.ToolFile {
			f := s.add("/tool", []byte("real"))
			f.SHA256 = strings.Repeat("0", 64)
			return f
		}, "SHA-256"},
		{"a file larger than declared", func(s *server) schema.ToolFile {
			f := s.add("/tool", []byte("much longer than said"))
			f.Size = 4
			return f
		}, "bytes"},
		{"a file smaller than declared", func(s *server) schema.ToolFile {
			f := s.add("/tool", []byte("ab"))
			f.Size = 40
			return f
		}, "bytes"},
		{"a file that isn't there", func(s *server) schema.ToolFile {
			f := s.add("/tool", []byte("ab"))
			f.URL = s.URL + "/missing"
			return f
		}, "404"},
		{"an address that isn't https", func(s *server) schema.ToolFile {
			f := s.add("/tool", []byte("ab"))
			f.URL = strings.Replace(f.URL, "https://", "http://", 1)
			return f
		}, "https://"},
		{"no SHA-256", func(s *server) schema.ToolFile {
			f := s.add("/tool", []byte("ab"))
			f.SHA256 = ""
			return f
		}, "SHA-256"},
		{"a tar entry outside the folder", func(s *server) schema.ToolFile {
			return s.add("/t.tar.gz", tarGz(t, good, entry{name: "../escape", body: "x"}))
		}, "outside"},
		{"a tar entry with a full path", func(s *server) schema.ToolFile {
			return s.add("/t.tar.gz", tarGz(t, good, entry{name: "/etc/escape", body: "x"}))
		}, "outside"},
		{"a tar link", func(s *server) schema.ToolFile {
			return s.add("/t.tar.gz", tarGz(t, entry{name: prog, link: "/bin/sh"}))
		}, "link"},
		{"a zip entry outside the folder", func(s *server) schema.ToolFile {
			return s.add("/t.zip", zipOf(t, good, entry{name: "../../escape", body: "x"}))
		}, "outside"},
		{"a zip link", func(s *server) schema.ToolFile {
			return s.add("/t.zip", zipOf(t, entry{name: prog, link: "/bin/sh"}))
		}, "link"},
		{"an archive without the program", func(s *server) schema.ToolFile {
			return s.add("/t.tar.gz", tarGz(t, entry{name: "other", body: "x"}))
		}, "no file"},
		{"an entry twice", func(s *server) schema.ToolFile {
			return s.add("/t.tar.gz", tarGz(t, good, good))
		}, "twice"},
		{"too many files", func(s *server) schema.ToolFile {
			return s.add("/t.tar.gz", tarGz(t, good, entry{name: "a", body: "x"}, entry{name: "b", body: "x"}, entry{name: "c", body: "x"}))
		}, "more than 3 files"},
		{"an archive that unpacks too large", func(s *server) schema.ToolFile {
			return s.add("/t.tar.gz", tarGz(t, good, entry{name: "big", body: strings.Repeat("x", 200)}))
		}, "unpacks to more than"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer func(f int, u int64) { maxFiles, maxUnpacked = f, u }(maxFiles, maxUnpacked)
			maxFiles, maxUnpacked = 3, 100
			s := newServer(t)
			c := newCache(t, s)
			f := tc.file(s)
			_, err := c.Fetch(context.Background(), "tool", f, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Fetch error = %v, want one about %q", err, tc.want)
			}
			entries, _ := os.ReadDir(c.Dir)
			for _, e := range entries {
				t.Errorf("the cache kept %s after a refused file", e.Name())
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(c.Dir), "escape")); err == nil {
				t.Error("an entry was written outside the folder")
			}
		})
	}
}

func TestFetchRefusesARedirectToHTTP(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("x")) }))
	defer plain.Close()
	s := newServer(t)
	f := s.add("/tool", []byte("x"))
	s.Config.Handler = http.RedirectHandler(plain.URL+"/tool", http.StatusFound)
	c := New(filepath.Join(t.TempDir(), "tools"))
	// The default client, which refuses redirects away from https, with the test server's certificate.
	client := c.client()
	client.Transport = s.Client().Transport
	c.Client = client
	if _, err := c.Fetch(context.Background(), "tool", f, nil); err == nil || !strings.Contains(err.Error(), "isn't https") {
		t.Fatalf("Fetch error = %v, want a refused redirect", err)
	}
}

func TestListAndRemove(t *testing.T) {
	s := newServer(t)
	c := newCache(t, s)
	f := s.add("/tool", []byte("abcdef"))
	if _, err := c.Fetch(context.Background(), "tool", f, nil); err != nil {
		t.Fatal(err)
	}
	list, err := c.List()
	if err != nil || len(list) != 1 || list[0].SHA256 != f.SHA256 || list[0].Bytes != 6 {
		t.Fatalf("List = %+v, %v", list, err)
	}
	if err := c.Remove(f.SHA256); err != nil {
		t.Fatal(err)
	}
	if list, _ := c.List(); len(list) != 0 {
		t.Fatalf("List after Remove = %+v", list)
	}
	if err := c.Remove("../x"); err == nil {
		t.Error("Remove accepted a name that isn't a SHA-256")
	}
}
