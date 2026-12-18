package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/Ranjandas/urumi/internal/pack"
	"github.com/Ranjandas/urumi/internal/packmgr"
	"github.com/Ranjandas/urumi/internal/store"
	"github.com/spf13/cobra"
)

func askYesNo(in *bufio.Reader, out io.Writer, question string) bool {
	fmt.Fprintf(out, "%s [y/N]: ", question)
	line, _ := in.ReadString('\n')
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes"
}

// confirmTrust asks once per source before anything from a pack runs. It first lists what the exam
// does on this computer with the given profile.
func confirmTrust(cmd *cobra.Command, st *store.Store, packsDir, packDir, profile string, extra ...pack.HostItem) error {
	source := packmgr.New(packmgr.Config{Store: st, PacksDir: packsDir}).SourceOf(cmd.Context(), packDir)
	trusted, err := st.IsSourceTrusted(cmd.Context(), source)
	if err != nil || trusted {
		return err
	}
	out := cmd.ErrOrStderr()
	fmt.Fprintf(out, "This exam can run commands on your computer as you.\nSource: %s\n", source)
	var access []pack.HostItem
	if p, err := pack.Load(packDir); err == nil {
		access = pack.HostAccess(packDir, p, profile)
	}
	writeHostAccess(out, append(access, extra...))
	if !askYesNo(bufio.NewReader(cmd.InOrStdin()), out, "Do you trust this source?") {
		return errors.New("stopped, because the pack's source is not trusted. In scripts, add --trust")
	}
	return st.TrustSource(cmd.Context(), source)
}

// writeHostAccess prints what an exam does on this computer, grouped by area, with each item's
// level in words so that it reads without colour.
func writeHostAccess(out io.Writer, access []pack.HostItem) {
	if len(access) == 0 {
		fmt.Fprintln(out, "\nIt names nothing that it runs or reads on your computer.")
		return
	}
	access = pack.SortHostItems(append([]pack.HostItem(nil), access...))
	fmt.Fprintln(out, "\nWhat it does on your computer:")
	for _, area := range pack.Areas {
		first := true
		for _, it := range access {
			if it.Area != area.ID {
				continue
			}
			if first {
				fmt.Fprintf(out, "\n  %s\n", area.Title)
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
