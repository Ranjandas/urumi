// Command mxc downloads Microsoft's wxc-exec.exe, which Urumi's sandbox runs on Windows, and checks it.
//
//	go run ./scripts/mxc -out build/mxc
//
// It writes out/amd64/wxc-exec.exe and out/arm64/wxc-exec.exe, and the package's licence as
// out/LICENSE.md. The release puts them in the Windows downloads, and CI uses them for the Windows
// sandbox tests. It fails unless the package and both files are the exact ones Urumi expects.
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/Ranjandas/urumi/internal/sandbox"
)

func main() {
	out := flag.String("out", "build/mxc", "folder to write to")
	flag.Parse()
	if err := run(*out); err != nil {
		fmt.Fprintln(os.Stderr, "mxc:", err)
		os.Exit(1)
	}
}

func run(out string) error {
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Get(sandbox.MXCPackageURL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: %s", sandbox.MXCPackageURL, resp.Status)
	}
	pkg, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if got := sum(pkg); got != sandbox.MXCPackageSHA256 {
		return fmt.Errorf("the MXC package has SHA-256 %s, want %s", got, sandbox.MXCPackageSHA256)
	}

	want := map[string]string{"package/LICENSE.md": filepath.Join(out, "LICENSE.md")}
	hashes := map[string]string{}
	for arch, f := range sandbox.WxcExec {
		want[f.PackagePath] = filepath.Join(out, arch, sandbox.WxcExecName)
		hashes[f.PackagePath] = f.SHA256
	}
	gz, err := gzip.NewReader(bytes.NewReader(pkg))
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		dst, ok := want[h.Name]
		if !ok {
			continue
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			return err
		}
		if w, ok := hashes[h.Name]; ok && sum(b) != w {
			return fmt.Errorf("%s has SHA-256 %s, want %s", h.Name, sum(b), w)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, b, 0o755); err != nil {
			return err
		}
		fmt.Println("wrote", dst)
		delete(want, h.Name)
	}
	for name := range want {
		return fmt.Errorf("the MXC package has no %s", name)
	}
	return nil
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
