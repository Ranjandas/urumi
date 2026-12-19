package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/Ranjandas/urumi/internal/pack"
	"github.com/Ranjandas/urumi/internal/packmgr"
	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/internal/store"
	"github.com/spf13/cobra"
)

func askYesNo(in *bufio.Reader, out io.Writer, question string) bool {
	fmt.Fprintf(out, "%s [y/N]: ", question)
	line, _ := in.ReadString('\n')
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes"
}

// confirmTrust asks before anything from a pack runs: once per source, and again when the profile asks
// for more than the person agreed to. It first says what the scenario does on this computer with the given
// profile. A scenario that turns the sandbox off is asked about a second time.
func confirmTrust(cmd *cobra.Command, st *store.Store, packsDir, packDir, profile string, extra ...pack.HostItem) error {
	p, err := pack.Load(packDir)
	if err != nil {
		return err
	}
	if profile == "" {
		profile = p.Infrastructure.DefaultProfile
	}
	rv := pack.Review(packDir, p, profile, sandbox.Enabled())
	if rv.Why == pack.WhySandbox {
		if err := sandbox.CheckStart(); err != nil {
			return err
		}
	}
	asked := pack.GrantFor(p.Infrastructure.Profiles[profile])
	if !sandbox.Enabled() || rv.Why == pack.WhyContainers {
		// Nothing to grant to the sandbox, but tools are still downloaded.
		asked = pack.Grant{Tools: asked.Tools}
	}
	mgr := packmgr.New(packmgr.Config{Store: st, PacksDir: packsDir})
	c, err := mgr.CheckConsent(cmd.Context(), packDir, p.Metadata.ID, profile, asked)
	if err != nil || !c.Needed() {
		return err
	}
	out := cmd.ErrOrStderr()
	if c.Trusted {
		fmt.Fprintf(out, "This scenario now asks for more than you agreed to.\nSource: %s\n", c.Source)
	} else {
		fmt.Fprintf(out, "This scenario can run commands on your computer.\nSource: %s\n", c.Source)
	}
	writeReview(out, rv, extra...)
	in := bufio.NewReader(cmd.InOrStdin())
	if !askYesNo(in, out, "Do you trust this source, and agree to what it asks for?") {
		return errors.New("stopped, because the pack's source is not trusted. In scripts, add --trust")
	}
	if c.NeedsUnsandboxed() && !askYesNo(in, out, "This scenario turns the sandbox off, so its commands can read and change any of your files and use the internet. Run it without the sandbox?") {
		return errors.New("stopped, because the scenario turns the sandbox off. In scripts, add --trust --allow-unsandboxed")
	}
	return mgr.Agree(cmd.Context(), c, p.Metadata.ID, profile)
}

// stateLine says in one line how contained the scenario is.
func stateLine(rv pack.HostReview) string {
	switch rv.State {
	case pack.StateUnsandboxed:
		if rv.Why == pack.WhyPack {
			return "UNSANDBOXED: this scenario turns Urumi's sandbox off. Its commands can do anything you can."
		}
		return "UNSANDBOXED: Urumi's sandbox is off on this computer, so the scenario's commands can do anything you can."
	case pack.StateMore:
		if len(rv.Asks) > 0 {
			return "Asks for more than the sandbox allows: it can " + joinAnd(rv.Asks) + "."
		}
		return "Asks for more: some of what it does is high risk."
	}
	if rv.Why == pack.WhySandbox {
		return "Contained: its commands run in Urumi's sandbox."
	}
	return "Contained: it runs only in containers or machines."
}

// joinAnd joins words as a sentence does: a, b and c.
func joinAnd(words []string) string {
	if len(words) <= 1 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

var grantWord = map[string]string{pack.GrantAllowed: "allowed", pack.GrantLimited: "limited", pack.GrantBlocked: "blocked"}

// writeReview prints how contained a scenario is and what it does on this computer, grouped by area, with
// each item's level in words so that it reads without colour.
func writeReview(out io.Writer, rv pack.HostReview, extra ...pack.HostItem) {
	fmt.Fprintf(out, "\n%s\n", stateLine(rv))
	access := pack.SortHostItems(append(append([]pack.HostItem(nil), rv.Items...), extra...))
	if len(access) == 0 {
		fmt.Fprintln(out, "\nIt names nothing that it runs or reads on your computer.")
		return
	}
	grants := map[string]string{}
	for _, a := range rv.Areas {
		grants[a.Area] = a.Grant
	}
	fmt.Fprintln(out, "\nWhat it does on your computer:")
	for _, area := range pack.Areas {
		first := true
		for _, it := range access {
			if it.Area != area.ID {
				continue
			}
			if first {
				if g := grantWord[grants[area.ID]]; g != "" {
					fmt.Fprintf(out, "\n  %s: %s\n", area.Title, g)
				} else {
					fmt.Fprintf(out, "\n  %s\n", area.Title)
				}
				first = false
			}
			fmt.Fprintf(out, "    %-9s %s\n", "["+it.Level+"]", it.Text)
			for _, d := range it.Details {
				fmt.Fprintf(out, "              %s\n", d)
			}
		}
	}
	fmt.Fprintln(out)
}
