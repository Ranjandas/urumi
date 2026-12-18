package cli

import (
	"testing"

	"github.com/Ranjandas/urumi/internal/server"
)

func TestDefaultCatalogCanBeTurnedOff(t *testing.T) {
	for value, want := range map[string]string{
		"":      server.DefaultCatalogURL,
		"0":     server.DefaultCatalogURL,
		"false": server.DefaultCatalogURL,
		"1":     "",
		"true":  "",
		"yes":   "",
	} {
		t.Setenv("URUMI_NO_DEFAULT_CATALOG", value)
		if got := defaultCatalogURL(); got != want {
			t.Errorf("URUMI_NO_DEFAULT_CATALOG=%q: %q, want %q", value, got, want)
		}
	}
}
