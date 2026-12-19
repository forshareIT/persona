package uiplacementsadapt_test

// Differential export for the Go ↔ Web uiplacements projection contract (#35380).
//
// The normal `go test ./internal/assistant/uiplacements/...` run (without
// PERSONA_UIPLACEMENTS_DIFF_CASES) performs a small, deterministic self-check and
// needs no Node. The Web differential test sets PERSONA_UIPLACEMENTS_DIFF_CASES and
// reads the single batch of generated cases plus the canonical Go projections from
// PERSONA_UIPLACEMENTS_DIFF_OUT (or the prefixed stdout line).
//
// The generator builds valid wire-level Layout/Recommendation/Scope values from a
// fixed catalog, drives the real exported uiplacementsadapt.Project (decode → domain
// Project → canonical wire), and records the result as the oracle the Web projection
// is compared against.

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/uiplacements/uiplacementsadapt"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"pgregory.net/rapid"
)

const diffExportMarker = "UI_PLACEMENTS_DIFF_JSON "

// diffExportDefaultSeed anchors the deterministic corpus to the tracking issue.
const diffExportDefaultSeed int64 = 35380

// diffDefaultCaseCount is the valid-case count the Web differential test requests. It
// also sizes the index space for a singular PERSONA_UIPLACEMENTS_DIFF_CASE selector when
// PERSONA_UIPLACEMENTS_DIFF_CASES is absent, so index N matches the Web envelope position.
const diffDefaultCaseCount = 150

type diffEnvelope struct {
	Version int        `json:"version"`
	Seed    int64      `json:"seed"`
	Count   int        `json:"count"`
	Cases   []diffCase `json:"cases"`
}

type diffCase struct {
	Seed           int64                                   `json:"seed"`
	Name           string                                  `json:"name"`
	Scope          string                                  `json:"scope"`
	ScopeLayers    []string                                `json:"scope_layers"`
	Layout         assistantwire.UIPlacementLayout         `json:"layout"`
	Recommendation assistantwire.UIPlacementRecommendation `json:"recommendation"`
	// Projection is the canonical Go single-scope wire result (adapt.Project). It is nil
	// when Go rejects the target scope.
	Projection []assistantwire.UIPlacementBucket `json:"projection"`
	// ReadEffective is the full multi-scope Effective aggregate from adapt.Read, the sheet
	// a client stores as snapshot.effective before filtering to one scope.
	ReadEffective []assistantwire.UIPlacementBucket `json:"read_effective,omitempty"`
	// GoError records the adapt Project error for intentionally unsupported scopes.
	GoError string `json:"go_error,omitempty"`
}

type diffRegion struct {
	id      string
	entries []string
}

var diffRegions = []diffRegion{
	{id: "crossdiff/actions", entries: []string{
		"crossdiff/actions.new", "crossdiff/actions.share", "crossdiff/actions.pin", "crossdiff/actions.more",
	}},
	{id: "crossdiff/nav", entries: []string{
		"crossdiff/nav.home", "crossdiff/nav.search", "crossdiff/nav.settings",
	}},
	{id: "crossdiff/meta", entries: []string{
		"crossdiff/meta.status", "crossdiff/meta.badge",
	}},
}

// diffScopes are all scopes the Go domain can project (values.go Scope.layers).
var diffScopes = []string{
	"global", "compact", "regular",
	"web:compact", "web:regular",
	"ios:compact", "macos:regular",
	"android:compact", "harmony:regular",
}

// diffBoundaryScopes are unrecognized scopes: Go's Scope.layers returns no layer and
// Project fails with bad("scope"). Web's scopeLayers returns [] and projectUIPlacements
// returns an empty sheet; that is the characterized forward-compatibility boundary.
var diffBoundaryScopes = []string{
	"unknown", "web:wide", "WEB:compact", ":compact", "web:", "client:huge",
}

var diffHosts = []string{"web", "ios", "macos", "android", "watch"}
var diffGroups = []string{"", "group-primary", "group-secondary"}

// diffVisibilityChoices weights the three known values and occasionally an unknown
// stored spelling. Both ends must drop an uneditable visibility (values.go editable,
// projection.ts parseUIPlacementVisibility), so the differential still matches.
var diffVisibilityChoices = []string{"pinned", "more", "hidden", "pinned", "more", "hidden", "archived"}
var diffSlots = []string{"slot-top", "slot-bottom", "slot-inline"}
var diffEntryVariants = []string{"ev-icon", "ev-label", "ev-icon-label"}
var diffRegionVariants = []string{"rv-default", "rv-compact", "rv-large"}
var diffAnchors = []string{"disclosure", "dot"}

// diffScopeLayers is a test-only mirror of uiplacements.Scope.layers (values.go). It
// emits the chain the Web scopeLayers must match; the exporter also checks its
// empty/non-empty verdict against the real Project result on every case.
func diffScopeLayers(scope string) []string {
	switch scope {
	case "global":
		return []string{"global"}
	case "compact", "regular":
		return []string{"global", scope}
	}
	client, formFactor, ok := strings.Cut(scope, ":")
	if ok && (formFactor == "compact" || formFactor == "regular") && diffValidNamespace(client) {
		return []string{"global", formFactor, scope}
	}
	return nil
}

func diffValidNamespace(name string) bool {
	if name == "" {
		return false
	}
	if !(name[0] >= 'a' && name[0] <= 'z') {
		return false
	}
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func diffPick[T any](t *rapid.T, items []T) T {
	return items[rapid.IntRange(0, len(items)-1).Draw(t, "pick")]
}

func diffChance(t *rapid.T, percent int) bool {
	return rapid.IntRange(0, 99).Draw(t, "chance") < percent
}

// diffShuffled returns a deterministic random permutation of indices/items.
func diffShuffled[T any](t *rapid.T, items []T) []T {
	out := append([]T(nil), items...)
	for i := len(out) - 1; i > 0; i-- {
		j := rapid.IntRange(0, i).Draw(t, "shuffle")
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func diffSubset[T any](t *rapid.T, items []T, includePercent int) []T {
	var out []T
	for _, item := range items {
		if diffChance(t, includePercent) {
			out = append(out, item)
		}
	}
	return out
}

func diffHostSet(t *rapid.T) []string {
	hosts := diffSubset(t, diffHosts, 65)
	if len(hosts) == 0 {
		// Cover the explicit empty list (inapplicable everywhere); otherwise give the
		// binding one host so the intersection logic still runs. Always non-nil: the wire
		// field is a required array and must never serialize as null.
		if diffChance(t, 50) {
			return []string{}
		}
		return []string{diffPick(t, diffHosts)}
	}
	return hosts
}

func diffIntPtr(v int) *int { return &v }

// diffBuildBucket builds one valid wire bucket for a region in one scope. When
// recommendation is true the bucket supplies availability bindings only.
func diffBuildBucket(t *rapid.T, region diffRegion, scope string, recommendation bool) assistantwire.UIPlacementBucket {
	bucket := assistantwire.UIPlacementBucket{
		Scope:    assistantwire.UIPlacementScope(scope),
		RegionID: assistantwire.UIPlacementRegionID(region.id),
		Entries:  []assistantwire.UIPlacementEntry{},
	}
	entryIDs := diffSubset(t, region.entries, 72)
	for _, id := range entryIDs {
		entry := assistantwire.UIPlacementEntry{ID: assistantwire.UIPlacementID(id)}
		if recommendation {
			entry.Binding = &assistantwire.UIPlacementBinding{
				Group: diffPick(t, diffGroups),
				Hosts: diffHostSet(t),
			}
		} else {
			if diffChance(t, 82) {
				entry.Visibility = assistantwire.UIPlacementVisibility(diffPick(t, diffVisibilityChoices))
			}
			if diffChance(t, 86) {
				entry.Binding = &assistantwire.UIPlacementBinding{
					Group: diffPick(t, diffGroups),
					Hosts: diffHostSet(t),
				}
			}
			if diffChance(t, 32) {
				entry.Slot = assistantwire.UIPlacementSlotID(diffPick(t, diffSlots))
			}
			if diffChance(t, 32) {
				entry.Variant = assistantwire.UIPlacementEntryVariantID(diffPick(t, diffEntryVariants))
			}
		}
		bucket.Entries = append(bucket.Entries, entry)
	}

	if !recommendation {
		// Order permutations name present entries and sometimes dormant anchors.
		if diffChance(t, 62) {
			orderPool := append([]string(nil), region.entries...)
			order := diffShuffled(t, orderPool)
			keep := rapid.IntRange(1, len(order)).Draw(t, "order-keep")
			order = order[:keep]
			if diffChance(t, 22) {
				// A dormant anchor is valid: RestoreBucket accepts order IDs absent from entries.
				order = append(order, region.id+".dormant")
			}
			bucket.Order = make([]assistantwire.UIPlacementID, 0, len(order))
			for _, id := range order {
				bucket.Order = append(bucket.Order, assistantwire.UIPlacementID(id))
			}
		}
		if diffChance(t, 42) {
			bucket.Limit = diffIntPtr(rapid.IntRange(0, 6).Draw(t, "limit"))
		}
		if diffChance(t, 34) {
			bucket.Variant = assistantwire.UIPlacementVariantID(diffPick(t, diffRegionVariants))
		}
		if diffChance(t, 38) {
			indent := &assistantwire.UIPlacementIndent{Anchor: assistantwire.UIPlacementIndentAnchor(diffPick(t, diffAnchors))}
			if diffChance(t, 80) {
				indent.HeadingUnits = diffIntPtr(rapid.IntRange(0, 4).Draw(t, "heading"))
			}
			if diffChance(t, 80) {
				indent.RowUnits = diffIntPtr(rapid.IntRange(0, 5).Draw(t, "row"))
			}
			bucket.Indent = indent
		}
	}
	return bucket
}

// diffBuildSheet builds one valid sheet: every region appears in a random subset of
// scopes, giving overlapping global/form-factor/client layers.
func diffBuildSheet(t *rapid.T, recommendation bool) []assistantwire.UIPlacementBucket {
	regions := diffShuffled(t, diffRegions)
	buckets := make([]assistantwire.UIPlacementBucket, 0, len(regions)*len(diffScopes))
	for _, region := range regions {
		scopes := diffSubset(t, diffScopes, 58)
		scopes = diffShuffled(t, scopes)
		for _, scope := range scopes {
			buckets = append(buckets, diffBuildBucket(t, region, scope, recommendation))
		}
	}
	return buckets
}

func diffBuildLayout(t *rapid.T) assistantwire.UIPlacementLayout {
	return assistantwire.UIPlacementLayout{
		Owner: assistantwire.UIPlacementOwnerRef{
			Kind:      "hub_public",
			HubScope:  "example-hub",
			ManagerID: "layout-manager",
		},
		Revision:  assistantwire.UIPlacementRevision("diff-rev-1"),
		Baseline:  diffBuildSheet(t, false),
		Overrides: diffBuildSheet(t, false),
	}
}

func diffBuildRecommendation(t *rapid.T, seed int64) assistantwire.UIPlacementRecommendation {
	return assistantwire.UIPlacementRecommendation{
		Digest:   "diff-digest-" + strconv.FormatInt(seed, 10),
		Baseline: diffBuildSheet(t, true),
	}
}

// diffLayoutNamesScope reports whether either accepted layout sheet names the scope.
func diffLayoutNamesScope(layout assistantwire.UIPlacementLayout, scope string) bool {
	for _, bucket := range layout.Baseline {
		if string(bucket.Scope) == scope {
			return true
		}
	}
	for _, bucket := range layout.Overrides {
		if string(bucket.Scope) == scope {
			return true
		}
	}
	return false
}

// diffCaseSpec is one position in the canonical ordered corpus the Web envelope indexes:
// valid cases first (seed base+i, scopes cycle through diffScopes), then the six
// unsupported-scope boundary cases. The batch export and the singular CASE selector both
// build through diffCorpusSpecs so an index means exactly the same case in both modes.
type diffCaseSpec struct {
	seed     int64
	scope    string
	name     string
	boundary bool
}

// diffCorpusSpecs builds the ordered spec list for a base seed and valid-case count.
// Slice position is the corpus index the Web envelope and CASE=<index> selector use.
func diffCorpusSpecs(base int64, count int) []diffCaseSpec {
	specs := make([]diffCaseSpec, 0, count+len(diffBoundaryScopes))
	for i := 0; i < count; i++ {
		scope := diffScopes[i%len(diffScopes)]
		specs = append(specs, diffCaseSpec{
			seed:     base + int64(i),
			scope:    scope,
			name:     fmt.Sprintf("random/%s#%d", scope, i),
			boundary: false,
		})
	}
	for j, scope := range diffBoundaryScopes {
		specs = append(specs, diffCaseSpec{
			seed:     base + 900000 + int64(j),
			scope:    scope,
			name:     "boundary/" + scope,
			boundary: true,
		})
	}
	return specs
}

// diffSelectSpec resolves PERSONA_UIPLACEMENTS_DIFF_CASE: a corpus index (the Web envelope
// position), a unique case name (e.g. "random/compact#1" or "boundary/unknown"), or a
// bare boundary scope. A repeating valid scope is rejected because it names many cases.
func diffSelectSpec(selector string, base int64, count int) (diffCaseSpec, error) {
	specs := diffCorpusSpecs(base, count)
	selector = strings.TrimSpace(selector)
	if idx, err := strconv.Atoi(selector); err == nil {
		if idx < 0 || idx >= len(specs) {
			return diffCaseSpec{}, fmt.Errorf("index %d out of range 0..%d", idx, len(specs)-1)
		}
		return specs[idx], nil
	}
	for _, spec := range specs {
		if spec.name == selector {
			return spec, nil
		}
	}
	for _, spec := range specs {
		if spec.boundary && spec.scope == selector {
			return spec, nil
		}
	}
	scopeMatches := 0
	for _, spec := range specs {
		if spec.scope == selector {
			scopeMatches++
		}
	}
	if scopeMatches > 1 {
		return diffCaseSpec{}, fmt.Errorf("scope %q matches %d cases; use the numeric index or a unique name such as random/<scope>#<i>", selector, scopeMatches)
	}
	return diffCaseSpec{}, fmt.Errorf("unknown case selector %q; use an index 0..%d, a unique name, or a boundary scope", selector, len(specs)-1)
}

// diffGenerateCase draws one deterministic case from a rapid seed and computes the
// real Go projection oracle.
func diffGenerateCase(t *testing.T, seed int64, scope, name string, boundary bool) diffCase {
	t.Helper()
	input := rapid.Custom(func(rt *rapid.T) diffCase {
		c := diffCase{Seed: seed, Scope: scope, Name: name}
		c.Layout = diffBuildLayout(rt)
		c.Recommendation = diffBuildRecommendation(rt, seed)
		if !boundary && !diffLayoutNamesScope(c.Layout, scope) {
			// Guarantee the target scope is named in the accepted layout so adapt.Read's
			// projectionScopes materializes it and the aggregate scope sheet is non-empty.
			// Production's presentation recommendation always names web:compact/web:regular
			// too. The scope is absent from the layout, so this cannot duplicate an existing
			// (region, scope) bucket, which restore rejects.
			c.Layout.Baseline = append(c.Layout.Baseline, diffBuildBucket(rt, diffRegions[len(diffRegions)-1], scope, false))
		}
		c.ScopeLayers = diffScopeLayers(scope)
		return c
	}).Example(int(seed))

	raw, err := json.Marshal(input.Layout)
	if err != nil {
		t.Fatalf("seed %d: marshal layout: %v", seed, err)
	}
	record := uiplacementsadapt.Record{Stored: raw, EntryPresentation: true}
	state, rerr := uiplacementsadapt.Read(record, input.Recommendation)
	if rerr != nil {
		t.Fatalf("seed %d scope %q: unexpected Read error: %v", seed, scope, rerr)
	}
	input.ReadEffective = state.Effective
	projection, perr := uiplacementsadapt.Project(record, input.Recommendation, assistantwire.UIPlacementScope(scope))
	if perr != nil {
		if !boundary {
			t.Fatalf("seed %d scope %q: unexpected Project error: %v\nlayout=%s", seed, scope, perr, mustJSON(input.Layout))
		}
		input.GoError = perr.Error()
		input.Projection = nil
		return input
	}
	if boundary {
		t.Fatalf("seed %d scope %q: boundary scope unexpectedly projected: %s", seed, scope, mustJSON(projection))
	}
	// Mirror/real rule agreement: a projectable scope must have a non-empty chain.
	if len(input.ScopeLayers) == 0 {
		t.Fatalf("seed %d scope %q: mirror chain empty but Project succeeded", seed, scope)
	}
	input.Projection = projection
	return input
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func diffBaseSeed() int64 {
	if raw := os.Getenv("RAPID_SEED"); raw != "" {
		if seed, err := strconv.ParseInt(raw, 10, 64); err == nil {
			return seed
		}
	}
	return diffExportDefaultSeed
}

// diffCaseCountFromEnv reads the batch count for index sizing; a singular selector
// without an explicit count uses the same 150-case corpus the Web test loads.
func diffCaseCountFromEnv() int {
	if raw := os.Getenv("PERSONA_UIPLACEMENTS_DIFF_CASES"); raw != "" {
		if count, err := strconv.Atoi(raw); err == nil && count >= 1 {
			return count
		}
	}
	return diffDefaultCaseCount
}

// diffEmitEnvelope writes the envelope to PERSONA_UIPLACEMENTS_DIFF_OUT when set, otherwise
// prints the prefixed stdout marker for manual runs with `go test -v`.
func diffEmitEnvelope(t *testing.T, envelope diffEnvelope) {
	t.Helper()
	data, err := json.Marshal(envelope)
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}
	if out := os.Getenv("PERSONA_UIPLACEMENTS_DIFF_OUT"); out != "" {
		if err := os.WriteFile(out, data, 0o644); err != nil {
			t.Fatalf("write %s: %v", out, err)
		}
		// The file is the machine channel; keep the Go test's captured stdout small.
		t.Logf("exported %d uiplacements differential case(s) (seed %d) to %s", envelope.Count, envelope.Seed, out)
		return
	}
	// Prefixed stdout channel for manual runs with `go test -v` and no OUT file.
	fmt.Printf("%s%s\n", diffExportMarker, string(data))
	t.Logf("exported %d uiplacements differential case(s) (seed %d)", envelope.Count, envelope.Seed)
}

// TestExportUIPlacementsDifferentialCases is the env-triggered exporter.
//
// Modes:
//   - PERSONA_UIPLACEMENTS_DIFF_CASE=<index|name>: export one precise case for replay;
//   - PERSONA_UIPLACEMENTS_DIFF_CASES=<n>: export n valid cases plus the boundaries;
//   - neither: a tiny deterministic self-check for ordinary `go test ./...`.
func TestExportUIPlacementsDifferentialCases(t *testing.T) {
	if selector := os.Getenv("PERSONA_UIPLACEMENTS_DIFF_CASE"); selector != "" {
		base := diffBaseSeed()
		spec, err := diffSelectSpec(selector, base, diffCaseCountFromEnv())
		if err != nil {
			t.Fatalf("PERSONA_UIPLACEMENTS_DIFF_CASE=%q: %v", selector, err)
		}
		c := diffGenerateCase(t, spec.seed, spec.scope, spec.name, spec.boundary)
		diffEmitEnvelope(t, diffEnvelope{Version: 1, Seed: base, Count: 1, Cases: []diffCase{c}})
		return
	}

	countRaw := os.Getenv("PERSONA_UIPLACEMENTS_DIFF_CASES")
	if countRaw == "" {
		// Fast self-check for ordinary `go test ./...`: a handful of fixed-seed cases
		// must generate and project without panicking or failing.
		for i := int64(0); i < 6; i++ {
			seed := diffExportDefaultSeed + i
			scope := diffScopes[i%int64(len(diffScopes))]
			c := diffGenerateCase(t, seed, scope, "selfcheck/"+scope, false)
			if c.Projection == nil {
				t.Fatalf("self-check seed %d: nil projection", seed)
			}
			boundary := diffGenerateCase(t, seed+100000, diffBoundaryScopes[i%int64(len(diffBoundaryScopes))],
				"boundary/"+diffBoundaryScopes[i%int64(len(diffBoundaryScopes))], true)
			if boundary.GoError == "" {
				t.Fatalf("self-check boundary seed %d: expected error", seed)
			}
		}
		return
	}

	count, err := strconv.Atoi(countRaw)
	if err != nil || count < 1 {
		t.Fatalf("PERSONA_UIPLACEMENTS_DIFF_CASES must be a positive integer, got %q", countRaw)
	}
	base := diffBaseSeed()
	specs := diffCorpusSpecs(base, count)
	envelope := diffEnvelope{Version: 1, Seed: base, Cases: make([]diffCase, 0, len(specs))}
	for _, spec := range specs {
		// Index i valid cases cycle scopes deterministically so every inheritance chain
		// is well covered, while rapid still randomizes all bucket content from the seed.
		envelope.Cases = append(envelope.Cases, diffGenerateCase(t, spec.seed, spec.scope, spec.name, spec.boundary))
	}
	envelope.Count = len(envelope.Cases)
	diffEmitEnvelope(t, envelope)
}
