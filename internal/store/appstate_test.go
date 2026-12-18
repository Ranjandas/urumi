package store

import (
	"path/filepath"
	"testing"
)

func TestAppStateIsSetOnce(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "urumi.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	if _, ok, err := st.GetAppState(ctx, "k"); err != nil || ok {
		t.Fatalf("unset key: ok=%v err=%v", ok, err)
	}
	if won, err := st.SetAppStateOnce(ctx, "k", "first"); err != nil || !won {
		t.Fatalf("first set: won=%v err=%v", won, err)
	}
	if won, err := st.SetAppStateOnce(ctx, "k", "second"); err != nil || won {
		t.Fatalf("second set: won=%v err=%v", won, err)
	}
	if v, ok, _ := st.GetAppState(ctx, "k"); !ok || v != "first" {
		t.Errorf("value = %q %v, want the first", v, ok)
	}
}
