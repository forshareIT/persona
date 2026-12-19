//go:build !assistant_shard || assistant_models

package assistant

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestManagedProfileBindingsSaveReadbackAndExplicitApply(t *testing.T) {
	s, _, st := managedProfileService(t)
	ctx := context.Background()
	live := models.ModelRecord{Revision: 3, Binding: ModelBinding{Provider: "launcher.gw", Model: "live-old"}}
	if err := st.PutSetting(ctx, models.ModelRecordKey("agent.new"), live); err != nil {
		t.Fatal(err)
	}
	tiers := map[string]models.ModelTier{"dev": {Launcher: "gw", Model: "tier-old", Aliases: []string{"standard"}}}
	storeProfiles(t, st, models.ModelProfile{ID: "performance", Name: "Performance",
		Purposes:  map[string]ModelBinding{"agent.new": {Provider: "launcher.gw", Model: "profile-old"}},
		Launchers: map[string]models.LauncherModels{"gw": {SmallModel: models.ProfileValue("profile-small"), Effort: models.ProfileValue("low")}}, Tiers: tiers})
	if err := st.PutSetting(ctx, models.ModelProfileStateKey, models.ModelProfileState{Active: "performance"}); err != nil {
		t.Fatal(err)
	}
	tiersBefore := managedJSON(t, tiers)
	saveOnly := i18n.T(i18n.Default, "assistant-settings_tool.model_profile_save_only")
	result := runManagedProfileTool(t, s, "persona_settings", map[string]any{"action": "set", "key": modelProfileBindingsKey,
		"value": map[string]any{"profile": "performance", "purposes": map[string]any{
			"agent.new": map[string]any{"provider": "launcher.gw", "model": "profile-new", "effort": "high"}},
			"launchers": map[string]any{"gw": map[string]any{"small_model": nil, "effort": "medium"}}}}, true,
		func(card proto.Interaction) {
			if card.ToolName != "persona_settings" {
				t.Errorf("card tool = %s", card.ToolName)
			}
			for _, text := range []string{"purposes.agent.new", "profile-old", "profile-new", "launchers.gw.small_model", "profile-small", saveOnly} {
				if !strings.Contains(card.Summary, text) {
					t.Errorf("card lacks %q:\n%s", text, card.Summary)
				}
			}
		}, nil)
	var saved struct {
		Revision int64                   `json:"revision"`
		Profile  models.ModelProfileView `json:"profile"`
		Note     string                  `json:"note"`
	}
	if err := json.Unmarshal([]byte(managedToolText(t, result)), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Revision != 2 || saved.Profile.Purposes["agent.new"].Model != "profile-new" || saved.Note != saveOnly {
		t.Fatalf("save result: %+v", saved)
	}
	readBack := managedProfile(t, s, "performance")
	if readBack.Purposes["agent.new"] != (ModelBinding{Provider: "launcher.gw", Model: "profile-new", Effort: "high"}) ||
		readBack.Launchers["gw"].SmallModel == nil || *readBack.Launchers["gw"].SmallModel != "" || *readBack.Launchers["gw"].Effort != "medium" {
		t.Fatalf("read-back: %+v", readBack)
	}
	if managedJSON(t, readBack.Tiers) != tiersBefore {
		t.Fatalf("bindings edit changed tiers: %s", managedJSON(t, readBack.Tiers))
	}
	if current, err := s.models().ModelRecord(ctx, "agent.new"); err != nil || !reflect.DeepEqual(current, live) {
		t.Fatalf("save changed current purpose: %+v %v", current, err)
	}
	if current := s.models().StoredLaunchers(ctx)[0]; current.SmallModel != "live-small" || current.Effort != "low" {
		t.Fatalf("save changed current launcher: %+v", current)
	}
	state, err := s.models().ReadModelProfileState(ctx)
	if err != nil || len(state.Events) != 1 {
		t.Fatalf("events: %+v %v", state.Events, err)
	}
	wantChanges := []string{"purposes.agent.new", "launchers.gw.small_model", "launchers.gw.effort"}
	if event := state.Events[0]; event.Action != "save" || event.To != "performance" || event.By.Kind != "assistant" || !slices.Equal(event.Changed, wantChanges) {
		t.Fatalf("save audit: %+v, want %v", event, wantChanges)
	}
	// Saving was deliberately not an apply. An explicit switch changes live settings and retains the standard rollback.
	requireProfileMCP(t, s, "model_profile_switch", map[string]any{"id": "performance"}, nil)
	if current, err := s.models().ModelRecord(ctx, "agent.new"); err != nil || current.Binding.Model != "profile-new" || current.Binding.Effort != "high" {
		t.Fatalf("explicit apply: %+v %v", current, err)
	}
	if current := s.models().StoredLaunchers(ctx)[0]; current.SmallModel != "" || current.Effort != "medium" {
		t.Fatalf("applied launcher: %+v", current)
	}
	if state, _ := s.models().ReadModelProfileState(ctx); len(state.RollbackStack()) == 0 {
		t.Fatal("explicit apply lost the existing switch rollback")
	}
}

func TestManagedProfileRevisionConflictAndDenialWriteNothing(t *testing.T) {
	for _, when := range []string{"revision conflict", "owner denies"} {
		t.Run(when, func(t *testing.T) {
			s, _, st := managedProfileService(t)
			storeProfiles(t, st, models.ModelProfile{ID: "performance", Name: "Performance"}, models.ModelProfile{ID: "economy", Name: "Economy"})
			args := map[string]any{"action": "set", "key": modelProfileBindingsKey, "value": map[string]any{
				"profile": "performance", "purposes": map[string]any{"assistant": map[string]any{"provider": "launcher.gw", "model": "approved-model"}}}}
			allow := when != "owner denies"
			result := runManagedProfileTool(t, s, "persona_settings", args, allow, nil, func() {
				if when == "revision conflict" {
					// Change another profile: the catalog revision, not just the target's before-image, must protect the card.
					if _, err := s.models().SaveModelProfile(context.Background(), nil, "economy", models.ProfileActor{Kind: "hub"}, func(p *models.ModelProfile, _ bool) error {
						p.Description = "edited while the card waited"
						return nil
					}); err != nil {
						t.Error(err)
					}
				}
			}, when == "revision conflict")
			text := managedToolText(t, result)
			if allow && !strings.Contains(text, "changed after the card") || !allow && !strings.Contains(text, "declined") {
				t.Fatalf("result: %s", text)
			}
			p := managedProfile(t, s, "performance")
			if _, ok := p.Purposes["assistant"]; ok {
				t.Fatalf("unapproved/stale binding was written: %+v", p.Purposes)
			}
			economy := managedProfile(t, s, "economy")
			if (economy.Description == "edited while the card waited") != allow {
				t.Fatalf("unrelated mutation was overwritten or missing: %+v", economy)
			}
			if allow && profilesOf(t, s).Revision != 2 || !allow && profilesOf(t, s).Revision != 1 {
				t.Fatalf("unexpected catalog revision %d", profilesOf(t, s).Revision)
			}
		})
	}
}

func TestManagedProfileClearPurposeRestoresInheritance(t *testing.T) {
	s, _, st := managedProfileService(t)
	ctx := context.Background()
	if err := st.PutSetting(ctx, models.ModelRecordKey("agent.new"), models.ModelRecord{Revision: 2, Binding: ModelBinding{Provider: "launcher.gw", Model: "explicit-old"}}); err != nil {
		t.Fatal(err)
	}
	storeProfiles(t, st, models.ModelProfile{ID: "performance", Name: "Performance", Purposes: map[string]ModelBinding{
		"agent.new": {Provider: "launcher.gw", Model: "profile-old"}}})
	result := runManagedProfileTool(t, s, "persona_settings", map[string]any{"action": "set", "key": modelProfileBindingsKey,
		"value": map[string]any{"profile": "performance", "purposes": map[string]any{"agent.new": nil}}}, true, nil, nil)
	managedToolText(t, result)
	p := managedProfile(t, s, "performance")
	binding, ok := p.Purposes["agent.new"]
	if !ok || binding != (ModelBinding{}) {
		t.Fatalf("null did not make an explicit inherit binding: %+v", p.Purposes)
	}
	requireProfileMCP(t, s, "model_profile_switch", map[string]any{"id": "performance"}, nil)
	if current, err := s.models().ModelRecord(ctx, "agent.new"); err != nil || current.Binding != (ModelBinding{}) {
		t.Fatalf("apply did not restore inheritance: %+v %v", current, err)
	}
}

func TestManagedProfileRejectsInvalidInputBeforeCard(t *testing.T) {
	s, _, st := managedProfileService(t)
	storeProfiles(t, st, models.ModelProfile{ID: "performance", Name: "Performance"})
	before := managedBusinessSnapshot(t, s, st)
	for _, value := range []map[string]any{
		{"profile": "performance", "purposes": map[string]any{"unknown": map[string]any{}}},
		{"profile": "performance", "purposes": map[string]any{"kb": map[string]any{"permission_mode": "plan"}}},
		{"profile": "performance", "purposes": map[string]any{"assistant": map[string]any{"provider": "bad provider"}}},
		{"profile": "performance", "purposes": map[string]any{"assistant": map[string]any{"model": "bad model"}}},
		{"profile": "performance", "purposes": map[string]any{"assistant": map[string]any{"api_key": "not-allowed"}}},
		{"profile": "performance", "launchers": map[string]any{"gw": map[string]any{"base_url": "https://example.invalid"}}},
	} {
		result := s.Tool(context.Background(), ToolCall{Name: "persona_settings", MachineID: "server", SessionID: "main",
			Arguments: json.RawMessage(managedJSON(t, map[string]any{"action": "set", "key": modelProfileBindingsKey, "value": value}))})
		if !result.IsError {
			t.Errorf("invalid value succeeded: %+v", value)
		}
	}
	if len(s.pendingQuestions()) != 0 {
		t.Fatal("invalid input created an approval card")
	}
	if after := managedBusinessSnapshot(t, s, st); !reflect.DeepEqual(after, before) {
		t.Fatal("invalid input changed model settings")
	}
}

func TestModelProfileCaptureCopiesLiveRolesAndPreservesCurrentConfiguration(t *testing.T) {
	s, _, st := managedProfileService(t)
	setCollaborationRoles(t, s, true)
	ctx := context.Background()
	live := models.ModelRecord{Revision: 4, Binding: ModelBinding{Provider: "launcher.gw", Model: "live-new", Effort: "high"}}
	if err := st.PutSetting(ctx, models.ModelRecordKey("agent.new"), live); err != nil {
		t.Fatal(err)
	}
	customTiers := map[string]models.ModelTier{"dev": {Launcher: "gw", Model: "kept-tier", Description: "Keep this preset",
		Candidates: []models.TierCandidate{{Launcher: "gw", Model: "kept-tier"}, {Launcher: "claude", Model: "fallback-model"}}, Aliases: []string{"standard"}}}
	storeProfiles(t, st, models.ModelProfile{ID: "performance", Name: "Performance", Purposes: map[string]ModelBinding{
		"agent.new": {Provider: "launcher.gw", Model: "stored-old"}}, Tiers: customTiers})
	captureNote := i18n.T(i18n.Default, "assistant-settings_tool.model_profile_capture_note")
	result := runManagedProfileTool(t, s, "model_profile_capture", map[string]any{"id": "performance"}, true, func(card proto.Interaction) {
		if card.ToolName != "model_profile_capture" || !strings.Contains(card.Summary, captureNote) {
			t.Errorf("capture card: %+v", card)
		}
	}, nil)
	managedToolText(t, result)
	p := managedProfile(t, s, "performance")
	if len(p.Purposes) != len(models.ModelCategoryIDs) || p.Purposes["agent.new"] != live.Binding {
		t.Fatalf("capture purposes: %+v", p.Purposes)
	}
	if got := p.Tiers["dev"]; got.Model != "live-new" || len(got.Candidates) != 0 || len(p.Tiers) != 5 {
		t.Fatalf("capture did not copy live roles: %s", managedJSON(t, p.Tiers))
	}
	if current, err := s.models().ModelRecord(ctx, "agent.new"); err != nil || !reflect.DeepEqual(current, live) {
		t.Fatalf("capture changed current purpose: %+v %v", current, err)
	}
	if current := s.models().StoredLaunchers(ctx)[0]; current.Model != "live-main" || current.SmallModel != "live-small" || current.Effort != "low" {
		t.Fatalf("capture changed current launcher: %+v", current)
	}
}
