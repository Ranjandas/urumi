package pack

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/pkg/schema"
)

func TestPictureTargets(t *testing.T) {
	md := "Intro ![net](./network.png) and ![a b](<my pic.png> \"title\").\n" +
		"A link [not a picture](./x.png), ![ref][diag] and ![diag2].\n" +
		"![web](https://example.com/p.png)\n\n" +
		"[diag]: images/d.svg\n[DIAG2]: <images/e e.png>\n"
	got := pictureTargets(md)
	want := []string{"./network.png", "my pic.png", "https://example.com/p.png", "images/d.svg", "images/e e.png"}
	if !slices.Equal(got, want) {
		t.Fatalf("pictureTargets = %q, want %q", got, want)
	}
}

func TestResolvePicture(t *testing.T) {
	cases := []struct{ dir, target, want, problem string }{
		{"prompts", "./net.png", "prompts/net.png", ""},
		{"prompts", "../images/net.PNG", "images/net.PNG", ""},
		{".", "net.svg?v=2#top", "net.svg", ""},
		{"prompts", "../../etc/x.png", "", "outside the pack"},
		{"prompts", "../solutions/answer.png", "", "solutions/"},
		{".", "graders/key.png", "", "graders/"},
		{".", "/etc/x.png", "", "relative"},
		{".", `images\x.png`, "", "forward slashes"},
		{".", "notes.txt", "", "only .png"},
		{".", "data:image/png;base64,AAAA", "", "isn't a file"},
		{".", "https://example.com/x.png", "", "isn't a file"},
	}
	for _, c := range cases {
		got, problem := ResolvePicture(c.dir, c.target)
		if got != c.want || (c.problem == "") != (problem == "") || !strings.Contains(problem, c.problem) {
			t.Errorf("ResolvePicture(%q, %q) = %q, %q; want %q and a problem with %q", c.dir, c.target, got, problem, c.want, c.problem)
		}
	}
}

// picturePack is a pack whose question shows some pictures, with others in the pack that no text shows.
func picturePack(t *testing.T) (string, *schema.Scenario) {
	t.Helper()
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("prompts/q1.md", "![net](./net.png)\n![key](../solutions/key.png)\n![web](https://example.com/w.png)\n![gone](gone.png)\n![out](./out.png)\n")
	write("INFRA.md", "![map](images/map.svg)\n")
	write("prompts/net.png", "PNG")
	write("images/map.svg", "<svg/>")
	write("images/unnamed.png", "PNG")
	write("solutions/key.png", "ANSWER")
	outside := filepath.Join(t.TempDir(), "secret.png")
	if err := os.WriteFile(outside, []byte("SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "prompts", "out.png")); err != nil {
		t.Fatal(err)
	}
	p := &schema.Scenario{}
	p.Infrastructure.Profiles = map[string]schema.ProfileSpec{"local": {TopologyFile: "INFRA.md"}}
	p.Questions = []schema.Question{{ID: "q1", PromptFile: "prompts/q1.md", Hints: []string{"See ![hint](images/map.svg)"}}}
	return dir, p
}

func TestReadPictureServesOnlyNamedPicturesInThePack(t *testing.T) {
	dir, p := picturePack(t)

	data, ctype, err := ReadPicture(dir, p, "prompts/net.png")
	if err != nil || string(data) != "PNG" || ctype != "image/png" {
		t.Fatalf("named picture: %q %q %v", data, ctype, err)
	}
	if _, ctype, err := ReadPicture(dir, p, "images/map.svg"); err != nil || ctype != "image/svg+xml" {
		t.Fatalf("Lab Brief picture: %q %v", ctype, err)
	}
	for _, name := range []string{"images/unnamed.png", "solutions/key.png", "urumi.yaml", "../secret.png"} {
		if _, _, err := ReadPicture(dir, p, name); !errors.Is(err, ErrPictureNotNamed) {
			t.Errorf("ReadPicture(%q) = %v, want ErrPictureNotNamed", name, err)
		}
	}
	// Named, but a link to a file outside the pack.
	if data, _, err := ReadPicture(dir, p, "prompts/out.png"); err == nil {
		t.Errorf("followed a link out of the pack: %q", data)
	}
}

func TestValidateWarnsAboutPicturesThatWontShow(t *testing.T) {
	dir, p := picturePack(t)
	var warnings []Issue
	warnPictures(dir, p, &warnings)
	var all []string
	for _, w := range warnings {
		all = append(all, w.Path+": "+w.Message)
	}
	text := strings.Join(all, "\n")
	for _, want := range []string{
		`questions[0].promptFile: picture "../solutions/key.png" won't show: files in solutions/`,
		`questions[0].promptFile: picture "https://example.com/w.png" is on the web`,
		`questions[0].promptFile: picture "gone.png" is missing`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("warnings don't include %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "net.png") || strings.Contains(text, "map.svg") {
		t.Errorf("warned about pictures that show:\n%s", text)
	}
}
