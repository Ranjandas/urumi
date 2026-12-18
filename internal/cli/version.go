package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	pkgdriver "github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/version"
	"github.com/spf13/cobra"
)

func newVersionCmd() *cobra.Command {
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print Urumi version, build metadata, supported schemas, and loaded drivers",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			info := version.Current()
			out := cmd.OutOrStdout()

			baseDir := ""
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				baseDir = filepath.Join(home, ".urumi")
			}

			var drivers []pkgdriver.DriverMetadata
			if reg, closeDrivers, err := newDefaultDriverRegistry(baseDir, baseDir); err == nil {
				defer closeDrivers()
				reg.LoadAll() // to show their versions, and whether they start
				drivers = reg.List()
			}

			if asJSON {
				payload := struct {
					version.Info
					Drivers []pkgdriver.DriverMetadata `json:"drivers"`
				}{
					Info:    info,
					Drivers: drivers,
				}
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(payload)
			}

			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			fmt.Fprintf(tw, "Urumi:\t%s\n", info.Version)
			fmt.Fprintf(tw, "Commit:\t%s\n", info.Commit)
			fmt.Fprintf(tw, "Built:\t%s\n", info.BuildDate)
			fmt.Fprintf(tw, "Go:\t%s\n", info.GoVersion)
			fmt.Fprintf(tw, "Platform:\t%s\n", info.Platform)
			fmt.Fprintf(tw, "Plugin Protocol:\t%s\n", info.PluginProtocol)
			fmt.Fprintf(tw, "Schemas:\tscenario=%s, catalog=%s, report=%s\n",
				info.Schemas.Scenario, info.Schemas.Catalog, info.Schemas.Report)
			if len(drivers) > 0 {
				var names []string
				for _, d := range drivers {
					kind := "plugin"
					if d.Builtin {
						kind = "builtin"
					}
					names = append(names, fmt.Sprintf("%s v%s (%s)", d.Name, d.Version, kind))
				}
				fmt.Fprintf(tw, "Drivers:\t%s\n", strings.Join(names, ", "))
			}
			return tw.Flush()
		},
	}

	cmd.Flags().BoolVar(&asJSON, "json", false, "Output version metadata as JSON")
	return cmd
}
