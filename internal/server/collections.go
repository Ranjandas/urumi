package server

import (
	"context"
	"path/filepath"

	"github.com/Ranjandas/urumi/internal/collection"
	"github.com/Ranjandas/urumi/internal/grader"
	"github.com/Ranjandas/urumi/internal/pack"
	"github.com/Ranjandas/urumi/internal/store"
	"github.com/Ranjandas/urumi/pkg/schema"
)

// collectionRef is a collection Urumi found in a pack.
type collectionRef struct {
	PackID    string
	PackTitle string
	Dir       string
	C         *schema.Collection
}

// collectionSummary is a collection, with the person's progress through it, for the Library.
type collectionSummary struct {
	ID          string                  `json:"id"`
	PackID      string                  `json:"packId"`
	PackTitle   string                  `json:"packTitle,omitempty"`
	Title       string                  `json:"title"`
	Version     string                  `json:"version"`
	Difficulty  string                  `json:"difficulty,omitempty"`
	Summary     string                  `json:"summary,omitempty"`
	Tags        []string                `json:"tags,omitempty"`
	Progression schema.Progression      `json:"progression"`
	Steps       []collectionStepSummary `json:"steps"`
	Passed      int                     `json:"passed"`
	Total       int                     `json:"total"`
	Path        string                  `json:"path"`
}

type collectionStepSummary struct {
	collection.StepState
	Title string `json:"title"`
	// Missing marks a step whose scenario isn't in the pack, so it can't be started.
	Missing bool `json:"missing,omitempty"`
}

// addCollections records the collections found under root. Collections outside a pack are left out: a collection
// lists scenarios of its own pack.
func addCollections(root string, subs []string, installed packOf, seen map[string]bool, out *[]collectionRef) {
	for _, sub := range subs {
		dir := filepath.Join(root, sub)
		owner := installed
		if owner.ID == "" {
			owner = nearestPack(dir, root)
		}
		if owner.ID == "" {
			continue
		}
		c, err := pack.LoadCollection(dir)
		if err != nil {
			continue
		}
		key := owner.ID + "/" + c.Metadata.ID
		if seen[key] {
			continue
		}
		seen[key] = true
		*out = append(*out, collectionRef{PackID: owner.ID, PackTitle: owner.Title, Dir: dir, C: c})
	}
}

// attemptsByPack reads every session with its report, grouped by pack.
func (s *Server) attemptsByPack(ctx context.Context) map[string][]collection.Attempt {
	out := map[string][]collection.Attempt{}
	sessions, err := s.store.ListSessions(ctx)
	if err != nil {
		return out
	}
	reports, err := s.store.ListReports(ctx)
	if err != nil {
		reports = map[string]store.ReportRecord{}
	}
	for _, rec := range sessions {
		a := collection.Attempt{ScenarioID: rec.ScenarioID, Mode: rec.Mode, State: rec.State}
		if a.ScenarioID == "" {
			a.ScenarioID = rec.PackID
		}
		if rep, ok := reports[rec.ID]; ok {
			a.HasReport, a.Passed, a.Percentage = true, rep.Passed, rep.Percentage
			if decoded, decErr := grader.DecodeReport([]byte(rep.ReportJSON)); rep.ReportJSON != "" && decErr == nil {
				a.Incomplete = decoded.IsIncomplete()
			}
		}
		out[rec.PackID] = append(out[rec.PackID], a)
	}
	return out
}

// summarizeCollections works out the person's progress through each collection.
func summarizeCollections(refs []collectionRef, byKey map[scenarioKey]scenarioRef, titles map[scenarioKey]string, attempts map[string][]collection.Attempt) []collectionSummary {
	out := make([]collectionSummary, 0, len(refs))
	for _, ref := range refs {
		titleOf := func(id string) string {
			if t := titles[scenarioKey{Pack: ref.PackID, Scenario: id}]; t != "" {
				return t
			}
			return id
		}
		prog := collection.Compute(ref.C, attempts[ref.PackID], titleOf)
		sum := collectionSummary{
			ID: ref.C.Metadata.ID, PackID: ref.PackID, PackTitle: ref.PackTitle,
			Title: ref.C.Metadata.Title, Version: ref.C.Metadata.Version, Difficulty: ref.C.Metadata.Difficulty,
			Summary: ref.C.Metadata.Summary, Tags: ref.C.Metadata.Tags, Progression: ref.C.Progression,
			Passed: prog.Passed, Total: prog.Total, Path: ref.Dir,
		}
		for _, st := range prog.Steps {
			_, found := byKey[scenarioKey{Pack: ref.PackID, Scenario: st.ScenarioID}]
			sum.Steps = append(sum.Steps, collectionStepSummary{StepState: st, Title: titleOf(st.ScenarioID), Missing: !found})
		}
		out = append(out, sum)
	}
	return out
}

// lockedReasons returns, for each scenario that is locked in every collection that lists it, why. A scenario that
// is open in any of its collections, or in none, can be started.
func lockedReasons(collections []collectionSummary) map[scenarioKey]string {
	reasons := map[scenarioKey]string{}
	open := map[scenarioKey]bool{}
	for _, c := range collections {
		for _, st := range c.Steps {
			key := scenarioKey{Pack: c.PackID, Scenario: st.ScenarioID}
			if st.State != collection.Locked {
				open[key] = true
				continue
			}
			if _, ok := reasons[key]; !ok {
				reasons[key] = st.Reason
			}
		}
	}
	for key := range open {
		delete(reasons, key)
	}
	return reasons
}

// collectionsAndLocks discovers the collections, works out progress, and says which scenarios are locked.
func (s *Server) collectionsAndLocks(ctx context.Context, d packDiscovery) ([]collectionSummary, map[scenarioKey]string) {
	titles := make(map[scenarioKey]string, len(d.packs))
	for _, p := range d.packs {
		titles[scenarioKey{Pack: p.PackID, Scenario: p.ID}] = p.Title
	}
	var attempts map[string][]collection.Attempt
	if len(d.collections) > 0 {
		attempts = s.attemptsByPack(ctx)
	}
	sums := summarizeCollections(d.collections, d.byKey, titles, attempts)
	return sums, lockedReasons(sums)
}
