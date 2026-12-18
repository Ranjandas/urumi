package cli

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/Ranjandas/urumi/internal/packmgr"
)

func newCatalogCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "catalog",
		Short: "Subscribe, sync, and list catalogs of packs, or build one",
	}
	cmd.AddCommand(newCatalogBuildCmd())
	cmd.AddCommand(newCatalogAddCmd())
	cmd.AddCommand(newCatalogListCmd())
	cmd.AddCommand(newCatalogSyncCmd())
	cmd.AddCommand(newCatalogRemoveCmd())
	return cmd
}

func newCatalogAddCmd() *cobra.Command {
	var dbPath string
	cmd := &cobra.Command{
		Use:   "add <url-or-path>",
		Short: "Subscribe to a catalog at a web address, or in a local file",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			mgr, closeFn, err := openPackManager(dbPath)
			if err != nil {
				return err
			}
			defer closeFn()

			sum, err := mgr.SubscribeCatalog(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Subscribed %s (%d pack(s))\n", sum.Name, sum.PackCount)
			return nil
		},
	}
	cmd.Flags().StringVar(&dbPath, "db", "", "Path to Urumi SQLite database")
	return cmd
}

func newCatalogListCmd() *cobra.Command {
	var dbPath string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List subscribed catalogs and indexed packs",
		RunE: func(cmd *cobra.Command, _ []string) error {
			mgr, closeFn, err := openPackManager(dbPath)
			if err != nil {
				return err
			}
			defer closeFn()

			catalogs, entries, err := mgr.ListCatalogs(cmd.Context())
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(map[string]any{"catalogs": catalogs, "entries": entries})
			}
			if len(catalogs) == 0 {
				fmt.Fprintln(out, "No catalogs subscribed.")
				return nil
			}
			for _, c := range catalogs {
				fmt.Fprintf(out, "Catalog: %s (%d packs) [%s]\n", c.Name, c.PackCount, c.URL)
			}
			for _, e := range entries {
				status := "available"
				if e.Installed {
					status = "installed"
				} else if !e.Compatible {
					status = "incompatible"
				}
				fmt.Fprintf(out, "  - %-20s v%-8s %-12s %s\n", e.ID, e.Version, status, e.Title)
				for _, item := range e.Contents {
					fmt.Fprintf(out, "      %s %s: %s\n", item.Kind, item.ID, item.Title)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&dbPath, "db", "", "Path to Urumi SQLite database")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output catalog entries as JSON")
	return cmd
}

func newCatalogSyncCmd() *cobra.Command {
	var dbPath string
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Refresh all subscribed catalogs",
		RunE: func(cmd *cobra.Command, _ []string) error {
			mgr, closeFn, err := openPackManager(dbPath)
			if err != nil {
				return err
			}
			defer closeFn()

			synced, err := mgr.SyncCatalogs(cmd.Context())
			if err != nil {
				return err
			}
			for _, c := range synced {
				fmt.Fprintf(cmd.OutOrStdout(), "Synced %s (%d pack(s))\n", c.Name, c.PackCount)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&dbPath, "db", "", "Path to Urumi SQLite database")
	return cmd
}

func newCatalogRemoveCmd() *cobra.Command {
	var dbPath string
	cmd := &cobra.Command{
		Use:   "remove <url-or-path>",
		Short: "Unsubscribe from a catalog index",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			mgr, closeFn, err := openPackManager(dbPath)
			if err != nil {
				return err
			}
			defer closeFn()

			if err := mgr.UnsubscribeCatalog(cmd.Context(), args[0]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Unsubscribed %s\n", args[0])
			return nil
		},
	}
	cmd.Flags().StringVar(&dbPath, "db", "", "Path to Urumi SQLite database")
	return cmd
}

func newCatalogBuildCmd() *cobra.Command {
	var opts packmgr.BuildOptions
	var outPath string
	cmd := &cobra.Command{
		Use:   "build [folder]",
		Short: "Write catalog.json for the packs in a Git repository",
		Long: `Reads the packs in a folder of a Git repository, validates each one with all its scenarios, and writes a
catalog that lists them, what is in them, and the commit to install. The folder can be a pack, or hold packs in
its subfolders. Commit your changes first: the catalog points to HEAD.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.Dir = "."
			if len(args) == 1 {
				opts.Dir = args[0]
			}
			cat, err := packmgr.BuildCatalog(cmd.Context(), opts)
			if err != nil {
				return err
			}
			raw, err := json.MarshalIndent(cat, "", "  ")
			if err != nil {
				return err
			}
			raw = append(raw, '\n')
			if outPath == "-" {
				_, err = cmd.OutOrStdout().Write(raw)
				return err
			}
			if err := os.WriteFile(outPath, raw, 0o644); err != nil {
				return err
			}
			scenarios := 0
			for _, p := range cat.Packs {
				scenarios += len(p.Contents)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Wrote %s: %d %s with %d %s, at commit %.12s\n", outPath,
				len(cat.Packs), plural(len(cat.Packs), "pack", "packs"), scenarios, plural(scenarios, "scenario", "scenarios"), cat.Packs[0].Commit)
			return nil
		},
	}
	cmd.Flags().StringVarP(&outPath, "out", "o", "catalog.json", "Where to write the catalog, or - for the standard output")
	cmd.Flags().StringVar(&opts.Source, "source", "", "The Git address people install from (default: the repository's origin)")
	cmd.Flags().StringVar(&opts.Ref, "ref", "", "The tag or branch that updates follow (default: a tag on HEAD, else the current branch)")
	cmd.Flags().StringVar(&opts.Name, "name", "", "The catalog's name (default: the pack's title, or the repository's name)")
	cmd.Flags().StringVar(&opts.Description, "description", "", "A line about the catalog")
	cmd.Flags().BoolVar(&opts.AllowLocal, "allow-local", false, "Accept a source on this computer, to try a catalog out")
	return cmd
}
