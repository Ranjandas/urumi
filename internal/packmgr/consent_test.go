package packmgr

import (
	"context"
	"testing"

	"github.com/Ranjandas/urumi/internal/pack"
)

// TestConsentAsksAgainWhenAPackAsksForMore follows one pack through updates: trusted with the defaults,
// then asking for the internet, then for a file, then turning the sandbox off.
func TestConsentAsksAgainWhenAPackAsksForMore(t *testing.T) {
	mgr, _, tmp := newSafetyManager(t)
	ctx := context.Background()
	dir := tmp // any folder: it isn't installed, so its source is its path
	check := func(asked pack.Grant) Consent {
		t.Helper()
		c, err := mgr.CheckConsent(ctx, dir, "demo", "local", asked)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	agree := func(c Consent) {
		t.Helper()
		if err := mgr.Agree(ctx, c, "demo", "local"); err != nil {
			t.Fatal(err)
		}
	}

	c := check(pack.Grant{})
	if !c.Needed() || c.Trusted || !c.Covered {
		t.Fatalf("a new source must be asked about, and the defaults need no grant: %+v", c)
	}
	agree(c)
	if c := check(pack.Grant{}); c.Needed() {
		t.Fatalf("asked again with nothing new: %+v", c)
	}

	internet := pack.Grant{Internet: true}
	c = check(internet)
	if !c.Needed() || !c.Trusted || c.Covered || c.NeedsUnsandboxed() {
		t.Fatalf("an update that asks for the internet must ask again: %+v", c)
	}
	agree(c)
	if c := check(internet); c.Needed() {
		t.Fatalf("asked again for what was agreed: %+v", c)
	}
	if c := mustCheck(t, mgr, dir, "demo", "other", internet); !c.Needed() {
		t.Fatalf("a grant for one profile must not cover another: %+v", c)
	}

	more := pack.Grant{Internet: true, Read: []string{"~/.kube/config"}}
	if c := check(more); !c.Needed() {
		t.Fatalf("a new file to read must ask again: %+v", c)
	}
	agree(check(more))
	if c := check(pack.Grant{Read: []string{"~/.kube/config"}}); c.Needed() {
		t.Fatalf("asking for less must not ask again: %+v", c)
	}

	off := pack.Grant{Off: true}
	c = check(off)
	if !c.Needed() || !c.NeedsUnsandboxed() {
		t.Fatalf("turning the sandbox off must ask, twice: %+v", c)
	}
	agree(c)
	if c := check(off); c.Needed() {
		t.Fatalf("asked again after agreeing to no sandbox: %+v", c)
	}
}

func mustCheck(t *testing.T, mgr *Manager, dir, id, profile string, asked pack.Grant) Consent {
	t.Helper()
	c, err := mgr.CheckConsent(context.Background(), dir, id, profile, asked)
	if err != nil {
		t.Fatal(err)
	}
	return c
}
