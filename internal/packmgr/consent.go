package packmgr

import (
	"context"
	"encoding/json"

	"github.com/Ranjandas/urumi/internal/pack"
)

// Consent is what a person must still agree to before a profile of a pack runs.
type Consent struct {
	// Source is where the pack came from.
	Source string
	// Trusted says the person already trusts the source.
	Trusted bool
	// Asked is what the profile asks for beyond the sandbox's defaults.
	Asked pack.Grant
	// Covered says the person already agreed to everything in Asked.
	Covered bool
}

// Needed reports whether the person must be asked.
func (c Consent) Needed() bool { return !c.Trusted || !c.Covered }

// NeedsUnsandboxed reports whether the person must also confirm, a second time, that the profile's
// commands run without the sandbox.
func (c Consent) NeedsUnsandboxed() bool { return c.Asked.Off && !c.Covered }

// CheckConsent looks up what the person has agreed to for this pack and profile. asked is what the profile
// asks for; pass the zero Grant when the sandbox is off on this computer, as there is nothing to grant.
func (m *Manager) CheckConsent(ctx context.Context, packDir, packID, profile string, asked pack.Grant) (Consent, error) {
	c := Consent{Source: m.SourceOf(ctx, packDir), Asked: asked}
	var err error
	if c.Trusted, err = m.store.IsSourceTrusted(ctx, c.Source); err != nil {
		return c, err
	}
	if !asked.Extra() {
		c.Covered = true
		return c, nil
	}
	have, err := m.grant(ctx, c.Source, packID, profile)
	if err != nil {
		return c, err
	}
	c.Covered = have.Covers(asked)
	return c, nil
}

// Agree keeps that the person trusts the source and agreed to what the profile asks for.
func (m *Manager) Agree(ctx context.Context, c Consent, packID, profile string) error {
	if !c.Trusted {
		if err := m.store.TrustSource(ctx, c.Source); err != nil {
			return err
		}
	}
	if c.Covered {
		return nil
	}
	have, err := m.grant(ctx, c.Source, packID, profile)
	if err != nil {
		return err
	}
	b, err := json.Marshal(have.Merge(c.Asked))
	if err != nil {
		return err
	}
	return m.store.SetSandboxGrant(ctx, c.Source, packID, profile, string(b))
}

func (m *Manager) grant(ctx context.Context, source, packID, profile string) (pack.Grant, error) {
	var g pack.Grant
	raw, err := m.store.SandboxGrant(ctx, source, packID, profile)
	if err != nil || raw == "" {
		return g, err
	}
	err = json.Unmarshal([]byte(raw), &g)
	return g, err
}
