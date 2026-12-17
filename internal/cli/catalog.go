package cli

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"
)

func newCatalogCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "catalog",
		Short: "Subscribe, sync, and list static catalog.v1 Exam Pack indexes",
	}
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
		Short: "Subscribe to a catalog.v1 index URL or local JSON file",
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
		Short: "Refresh all subscribed catalog.v1 indexes",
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
