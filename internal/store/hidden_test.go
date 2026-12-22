package store

import (
	"context"
	"testing"
)

func TestPackHiddenItems(t *testing.T) {
	ctx := context.Background()
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	if err := st.SetPackItemHidden(ctx, "", "s1", true); err == nil {
		t.Fatalf("expected error for empty packID")
	}

	// Hide whole pack and one scenario in another pack.
	if err := st.SetPackItemHidden(ctx, "pack-a", "", true); err != nil {
		t.Fatalf("hide pack-a: %v", err)
	}
	if err := st.SetPackItemHidden(ctx, "pack-b", "s1", true); err != nil {
		t.Fatalf("hide pack-b/s1: %v", err)
	}
	// Idempotent hide.
	if err := st.SetPackItemHidden(ctx, "pack-b", "s1", true); err != nil {
		t.Fatalf("hide pack-b/s1 again: %v", err)
	}

	got, err := st.ListHiddenItems(ctx)
	if err != nil {
		t.Fatalf("ListHiddenItems: %v", err)
	}
	if !got["pack-a"][""] {
		t.Fatalf("expected pack-a whole pack hidden, got %+v", got)
	}
	if !got["pack-b"]["s1"] || got["pack-b"][""] {
		t.Fatalf("expected only pack-b/s1 hidden, got %+v", got)
	}

	// Unhide scenario s1.
	if err := st.SetPackItemHidden(ctx, "pack-b", "s1", false); err != nil {
		t.Fatalf("unhide pack-b/s1: %v", err)
	}
	got, err = st.ListHiddenItems(ctx)
	if err != nil {
		t.Fatalf("ListHiddenItems after unhide: %v", err)
	}
	if len(got["pack-b"]) != 0 {
		t.Fatalf("expected pack-b empty after unhide, got %+v", got["pack-b"])
	}

	// Clear pack-a.
	if err := st.ClearPackHiddenItems(ctx, "pack-a"); err != nil {
		t.Fatalf("ClearPackHiddenItems: %v", err)
	}
	got, err = st.ListHiddenItems(ctx)
	if err != nil {
		t.Fatalf("ListHiddenItems after clear: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected no hidden items after clear, got %+v", got)
	}
}
