package pack

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Ranjandas/urumi/pkg/schema"
)

// Pictures in scenario text. Questions, hints and the Lab Brief are Markdown, so authors write
// ![a diagram](./network.png). Urumi serves such a picture only if the text names it, it is in the pack,
// and it isn't in graders/ or solutions/. Pictures on the web are never loaded: the app shows a link.

// PictureTypes maps the file extensions Urumi serves as pictures to their content types.
var PictureTypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
	".svg":  "image/svg+xml",
}

// MaxPictureSize is the largest picture Urumi serves.
const MaxPictureSize = 10 << 20

// hiddenPictureDirs are the pack's folders that hold answers. Pictures there are never served.
var hiddenPictureDirs = []string{"graders", "solutions"}

var (
	// ![alt](target "title") and ![alt](<target with spaces>)
	inlinePictureRe = regexp.MustCompile(`!\[[^\]]*\]\(\s*(?:<([^>]*)>|([^)\s]+))`)
	// ![alt][label], ![label][] and ![label]
	refPictureRe = regexp.MustCompile(`!\[([^\]]*)\](?:\[([^\]]*)\])?`)
	// [label]: target
	refDefRe = regexp.MustCompile(`(?m)^ {0,3}\[([^\]]+)\]:\s*(?:<([^>]*)>|(\S+))`)
	schemeRe = regexp.MustCompile(`^[a-z][a-z0-9+.-]*:`)
)

// PictureRef is one picture named in a pack's text.
type PictureRef struct {
	// Where names the text, such as questions[2].promptFile or the Lab Brief's file.
	Where string
	// Target is the address as written.
	Target string
	// Path is the picture's path in the pack, with forward slashes, for a picture in the pack.
	Path string
	// Remote is set for pictures on the web.
	Remote bool
	// Problem says why a local picture can't be served, if it can't.
	Problem string
}

// pictureTargets returns the pictures one Markdown text names, in order.
func pictureTargets(md string) []string {
	defs := map[string]string{}
	for _, m := range refDefRe.FindAllStringSubmatch(md, -1) {
		target := m[2]
		if target == "" {
			target = m[3]
		}
		defs[strings.ToLower(strings.TrimSpace(m[1]))] = target
	}
	var out []string
	for _, m := range inlinePictureRe.FindAllStringSubmatch(md, -1) {
		if m[1] != "" {
			out = append(out, m[1])
		} else {
			out = append(out, m[2])
		}
	}
	for _, m := range refPictureRe.FindAllStringSubmatchIndex(md, -1) {
		// An inline picture is followed by "(", and has already been counted.
		if m[1] < len(md) && md[m[1]] == '(' {
			continue
		}
		label := md[m[2]:m[3]]
		if m[4] >= 0 && m[5] > m[4] {
			label = md[m[4]:m[5]]
		}
		if target, ok := defs[strings.ToLower(strings.TrimSpace(label))]; ok {
			out = append(out, target)
		}
	}
	return out
}

// isRemotePicture says whether target is an address on the web, or anything else with a scheme.
func isRemotePicture(target string) bool {
	t := strings.ToLower(strings.TrimSpace(target))
	return strings.HasPrefix(t, "//") || schemeRe.MatchString(t)
}

// ResolvePicture turns a picture's address, written in a text in folder dir of the pack, into its path in
// the pack. It returns a problem instead if Urumi won't serve it.
func ResolvePicture(dir, target string) (string, string) {
	t := strings.TrimSpace(target)
	if i := strings.IndexAny(t, "?#"); i >= 0 {
		t = t[:i]
	}
	if t == "" || isRemotePicture(t) {
		return "", "it isn't a file in the pack"
	}
	if strings.HasPrefix(t, "/") || strings.Contains(t, `\`) {
		return "", "use a path relative to the text, with forward slashes"
	}
	p := path.Clean(path.Join(dir, t))
	if p == "." || p == ".." || strings.HasPrefix(p, "../") {
		return "", "it is outside the pack"
	}
	if first, _, _ := strings.Cut(p, "/"); slices.Contains(hiddenPictureDirs, first) {
		return "", fmt.Sprintf("files in %s/ are never shown to the person doing the scenario", first)
	}
	if _, ok := PictureTypes[strings.ToLower(path.Ext(p))]; !ok {
		return "", "Urumi shows only .png, .jpg, .jpeg, .gif, .webp and .svg files"
	}
	return p, ""
}

// PackPictures lists the pictures named in a pack's questions, hints and Lab Briefs.
func PackPictures(packDir string, p *schema.Scenario) []PictureRef {
	var refs []PictureRef
	add := func(where, dir, md string) {
		for _, target := range pictureTargets(md) {
			ref := PictureRef{Where: where, Target: target}
			if isRemotePicture(target) {
				ref.Remote = true
			} else {
				ref.Path, ref.Problem = ResolvePicture(dir, target)
			}
			refs = append(refs, ref)
		}
	}
	readText := func(where, file string) {
		if file == "" {
			return
		}
		raw, err := os.ReadFile(filepath.Join(packDir, filepath.FromSlash(file)))
		if err != nil {
			return
		}
		add(where, path.Dir(filepath.ToSlash(file)), string(raw))
	}
	for _, name := range slices.Sorted(maps.Keys(p.Infrastructure.Profiles)) {
		readText("infrastructure.profiles."+name+".topologyFile", p.Infrastructure.Profiles[name].TopologyFile)
	}
	for i, q := range p.Questions {
		readText(fmt.Sprintf("questions[%d].promptFile", i), q.PromptFile)
		add(fmt.Sprintf("questions[%d].connectionHint", i), ".", q.ConnectionHint)
		for j, h := range q.Hints {
			add(fmt.Sprintf("questions[%d].hints[%d]", i, j), ".", h)
		}
	}
	return refs
}

// ErrPictureNotNamed is returned for a picture that no text in the pack names.
var ErrPictureNotNamed = errors.New("no question or Lab Brief in this scenario shows that picture")

// ReadPicture reads a picture the pack's text names. It never follows links out of the pack.
func ReadPicture(packDir string, p *schema.Scenario, picture string) ([]byte, string, error) {
	named := false
	for _, ref := range PackPictures(packDir, p) {
		if ref.Problem == "" && !ref.Remote && ref.Path == picture {
			named = true
			break
		}
	}
	if !named {
		return nil, "", ErrPictureNotNamed
	}
	root, err := os.OpenRoot(packDir)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	f, err := root.Open(filepath.FromSlash(picture))
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, "", err
	}
	if !info.Mode().IsRegular() {
		return nil, "", fs.ErrNotExist
	}
	if info.Size() > MaxPictureSize {
		return nil, "", fmt.Errorf("the picture is larger than %d MB", MaxPictureSize>>20)
	}
	data := make([]byte, info.Size())
	if _, err := f.ReadAt(data, 0); err != nil && info.Size() > 0 {
		return nil, "", err
	}
	return data, PictureTypes[strings.ToLower(path.Ext(picture))], nil
}

// warnPictures reports pictures that won't show: missing ones, ones Urumi won't serve, and ones on the web.
func warnPictures(packDir string, p *schema.Scenario, warnings *[]Issue) {
	for _, ref := range PackPictures(packDir, p) {
		switch {
		case ref.Remote:
			*warnings = append(*warnings, Issue{Path: ref.Where, Message: fmt.Sprintf(
				"picture %q is on the web; Urumi shows a link instead of loading it, so put the picture in the pack", ref.Target)})
		case ref.Problem != "":
			*warnings = append(*warnings, Issue{Path: ref.Where, Message: fmt.Sprintf("picture %q won't show: %s", ref.Target, ref.Problem)})
		default:
			info, err := os.Stat(filepath.Join(packDir, filepath.FromSlash(ref.Path)))
			switch {
			case err != nil:
				*warnings = append(*warnings, Issue{Path: ref.Where, Message: fmt.Sprintf("picture %q is missing: there is no %s in the pack", ref.Target, ref.Path)})
			case info.Size() > MaxPictureSize:
				*warnings = append(*warnings, Issue{Path: ref.Where, Message: fmt.Sprintf("picture %q won't show: it is larger than %d MB", ref.Target, MaxPictureSize>>20)})
			}
		}
	}
}
