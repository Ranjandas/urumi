package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"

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

// confirmTrust asks once per source before anything from a pack runs.
func confirmTrust(cmd *cobra.Command, st *store.Store, packsDir, packDir string) error {
	source := packmgr.New(packmgr.Config{Store: st, PacksDir: packsDir}).SourceOf(cmd.Context(), packDir)
	trusted, err := st.IsSourceTrusted(cmd.Context(), source)
	if err != nil || trusted {
		return err
	}
	out := cmd.ErrOrStderr()
	fmt.Fprintf(out, "This exam can run commands on your computer as you.\nSource: %s\n", source)
	if !askYesNo(bufio.NewReader(cmd.InOrStdin()), out, "Do you trust this source?") {
		return errors.New("stopped, because the pack's source is not trusted. In scripts, add --trust")
	}
	return st.TrustSource(cmd.Context(), source)
}
