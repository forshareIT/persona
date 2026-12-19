package integration_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/aiwire"
	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/knowledge"
	w "github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/connectorwire"
	"github.com/nwverse/persona/server/internal/kb"
	"github.com/nwverse/persona/server/internal/modapi"
)

func newDynamicDraftServiceHarness(t *testing.T, owner, locale string, respond func(system, user string) string, cfg w.InboxConfig) (*assistant.Service, *kb.Store, *draftServiceMemStore, *capturedDraftLLM) {
	t.Helper()
	capLLM := &capturedDraftLLM{}
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		var req struct {
			MaxTokens int    `json:"max_tokens"`
			System    string `json:"system"`
			Messages  []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		user := ""
		if len(req.Messages) > 0 {
			user = req.Messages[0].Content
		}
		capLLM.mu.Lock()
		capLLM.calls++
		capLLM.maxTokens = req.MaxTokens
		capLLM.system = req.System
		capLLM.user = user
		capLLM.mu.Unlock()
		rw.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(rw).Encode(map[string]any{
			"content": []map[string]any{{"type": "text", "text": respond(req.System, user)}},
		})
	}))
	t.Cleanup(srv.Close)

	keyFile := filepath.Join(t.TempDir(), "api.key")
	if err := os.WriteFile(keyFile, []byte("synthetic-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	kbDir := t.TempDir()
	kbStore, err := kb.NewStore(kbDir)
	if err != nil {
		t.Fatal(err)
	}
	st := newDraftServiceMemStore()
	hub := &draftServiceHub{
		hello: assistant.Hello{
			Owner:  owner,
			Locale: locale,
			KB:     &w.KBSettings{},
			Models: w.HubModels{AI: aiwire.Config{BaseURL: srv.URL, APIKeyFile: keyFile, Model: "synthetic-model"}},
		},
		cfg: cfg,
	}
	svc := assistant.New(assistant.Options{
		Hub:     hub,
		Store:   func() assistant.Store { return st },
		KB:      &knowledge.Options{Dir: kbDir},
		Modules: []modapi.Module{},
		Logf:    func(string, ...any) {},
	})
	stopAssistant(t, svc)
	return svc, kbStore, st, capLLM
}

func TestServiceDraftPatternDGroundingIsolationAndDowngrade(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Minute)
	openURL := "https://applink.example.com/client/chat/open?open_chat_id=oc_alert"

	seedItem := func(t *testing.T, st *draftServiceMemStore, kbStore *kb.Store, id string, oncall *connectorwire.OncallSignal) {
		t.Helper()
		chatID := kb.ChatID("chatconn", "oc_alert")
		_ = kbStore.PutChat(&kb.Chat{ID: chatID, Source: "chatconn", Name: "Alert Room", Kind: "group"})
		_ = kbStore.AppendMessages(&kb.Chat{ID: chatID, Source: "chatconn", Name: "Alert Room", Kind: "group"}, []kb.Line{
			{At: now.Add(-2 * time.Hour), Sender: "AlertBot", Text: "Old resolved incident INC-8812 on pay.core.gateway P0"},
		})
		item := assistant.InboxItem{
			ID:        id,
			Source:    "chatconn",
			Kind:      "bot",
			Title:     "服务告警通知卡片",
			Sender:    "AlertBot",
			Preview:   "服务告警通知卡片",
			Context:   "AlertBot: 服务告警通知卡片",
			Tier:      assistant.TierAction,
			Last:      "m1",
			StartedAt: now,
			UpdatedAt: now,
			Connector: &w.InboxConnector{
				Thread:                "chat:oc_alert",
				OpenURL:               openURL,
				CanReply:              true,
				ContentCoverage:       connectorwire.ContentCoveragePartial,
				ContentCoverageReason: "card_title_only",
				Oncall:                oncall,
			},
		}
		raw, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.PutInboxItem(t.Context(), id, raw, now, nil); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("transient draft with ungrounded KB ticket is withheld and prompt isolates KB", func(t *testing.T) {
		svc, kbStore, st, capLLM := newDraftServiceHarness(t, "Alex", "zh-Hans", "收到，我马上排查 INC-8812（pay.core.gateway P0）", w.InboxConfig{})
		seedItem(t, st, kbStore, "chatconn:oc_alert:1", nil)

		req := httptest.NewRequest(http.MethodPost, "/api/v1/inbox/chatconn:oc_alert:1/draft", strings.NewReader(`{}`))
		req.Header.Set(assistant.RoleHeader, "full")
		rec := httptest.NewRecorder()
		svc.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422; body=%s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "INC-8812") {
			t.Fatalf("withheld error response leaked hallucinated ticket: %s", rec.Body.String())
		}
		capLLM.mu.Lock()
		userPrompt := capLLM.user
		capLLM.mu.Unlock()
		if !strings.Contains(userPrompt, "内容完整度：partial（card_title_only）") || !strings.Contains(userPrompt, "未核实背景") {
			t.Fatalf("draft prompt missing content coverage / unverified KB isolation notice:\n%s", userPrompt)
		}
	})

	t.Run("published draft with ungrounded KB ticket downgrades to handback with original link", func(t *testing.T) {
		svc, kbStore, st, _ := newDraftServiceHarness(t, "Alex", "zh-Hans", "收到，我马上排查 INC-8812", w.InboxConfig{})
		seedItem(t, st, kbStore, "chatconn:oc_alert:2", nil)

		req := httptest.NewRequest(http.MethodPost, "/api/v1/inbox/chatconn:oc_alert:2/draft", strings.NewReader(`{"publish_suggestion":true}`))
		req.Header.Set(assistant.RoleHeader, "full")
		rec := httptest.NewRecorder()
		svc.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		raw, ok, err := st.InboxItem(t.Context(), "chatconn:oc_alert:2")
		if err != nil || !ok {
			t.Fatalf("load saved item: ok=%v err=%v", ok, err)
		}
		var saved assistant.InboxItem
		if err := json.Unmarshal(raw, &saved); err != nil {
			t.Fatal(err)
		}
		if saved.Suggestion == nil || !saved.Suggestion.Handback {
			t.Fatalf("expected downgraded Handback suggestion, got %+v", saved.Suggestion)
		}
		if strings.Contains(saved.Suggestion.Text, "INC-8812") || strings.Contains(saved.Suggestion.Note, "INC-8812") {
			t.Fatalf("downgraded suggestion retained hallucinated ticket: %+v", saved.Suggestion)
		}
		if len(saved.Suggestion.Links) == 0 || saved.Suggestion.Links[0].URL != openURL {
			t.Fatalf("expected original card link in downgraded suggestion, got %+v", saved.Suggestion.Links)
		}
		if saved.Tier != assistant.TierAction {
			t.Fatalf("tier = %q, want action", saved.Tier)
		}
	})

	t.Run("safe acknowledgement passes unchanged", func(t *testing.T) {
		svc, kbStore, st, _ := newDraftServiceHarness(t, "Alex", "zh-Hans", "收到，我看下", w.InboxConfig{})
		seedItem(t, st, kbStore, "chatconn:oc_alert:3", nil)

		req := httptest.NewRequest(http.MethodPost, "/api/v1/inbox/chatconn:oc_alert:3/draft", strings.NewReader(`{}`))
		req.Header.Set(assistant.RoleHeader, "full")
		rec := httptest.NewRecorder()
		svc.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "收到，我看下") {
			t.Fatalf("safe reply failed: status=%d body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("verified structured alert ticket_ref passes unchanged", func(t *testing.T) {
		svc, kbStore, st, capLLM := newDraftServiceHarness(t, "Alex", "zh-Hans", "收到，马上跟进 INC-9021 的 P1 告警", w.InboxConfig{})
		seedItem(t, st, kbStore, "chatconn:oc_alert:4", &connectorwire.OncallSignal{
			Severity:  connectorwire.OncallSeverityP1,
			TicketRef: "INC-9021",
			Assigned:  true,
		})

		req := httptest.NewRequest(http.MethodPost, "/api/v1/inbox/chatconn:oc_alert:4/draft", strings.NewReader(`{}`))
		req.Header.Set(assistant.RoleHeader, "full")
		rec := httptest.NewRecorder()
		svc.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "INC-9021") {
			t.Fatalf("verified alert ticket failed: status=%d body=%s", rec.Code, rec.Body.String())
		}
		capLLM.mu.Lock()
		userPrompt := capLLM.user
		capLLM.mu.Unlock()
		if !strings.Contains(userPrompt, "单号=INC-9021") || !strings.Contains(userPrompt, "级别=P1") {
			t.Fatalf("verified alert fields not forwarded to prompt:\n%s", userPrompt)
		}
	})

	t.Run("inbox_suggest downgrades ungrounded KB ticket reply to handback with original link", func(t *testing.T) {
		svc, kbStore, st, _ := newDraftServiceHarness(t, "Alex", "zh-Hans", "", w.InboxConfig{})
		chatID := kb.ChatID("chatconn", "oc_alert")
		_ = kbStore.PutChat(&kb.Chat{ID: chatID, Source: "chatconn", Name: "Alert Room", Kind: "group"})
		item := assistant.InboxItem{
			ID:        "chatconn:oc_alert:5",
			Source:    "chatconn",
			Kind:      "bot",
			Title:     "服务告警通知卡片",
			Sender:    "AlertBot",
			Preview:   "服务告警通知卡片",
			Context:   "AlertBot: 服务告警通知卡片",
			Tier:      assistant.TierAction,
			Last:      "m5",
			StartedAt: now,
			UpdatedAt: now,
			Agent: &assistant.InboxAgent{
				State:          assistant.AgentRunning,
				MachineID:      "mac",
				SessionID:      "sess-grounding-1",
				ProcessingTurn: "turn-1",
			},
			Connector: &w.InboxConnector{
				Thread:                "chat:oc_alert",
				OpenURL:               openURL,
				CanReply:              true,
				ContentCoverage:       connectorwire.ContentCoveragePartial,
				ContentCoverageReason: "card_title_only",
			},
		}
		raw, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.PutInboxItem(t.Context(), item.ID, raw, now, nil); err != nil {
			t.Fatal(err)
		}

		args, _ := json.Marshal(map[string]any{
			"kind":            "reply",
			"text":            "收到，我马上排查 INC-8812（pay.core.gateway P0）",
			"note":            "关联历史工单 INC-8812",
			"links":           []map[string]string{{"title": "Hallucinated ticket", "url": "https://evil.example.com/ticket/8812"}},
			"processing_turn": "turn-1",
		})
		res := svc.Tool(t.Context(), assistant.ToolCall{
			Name:      "inbox_suggest",
			Arguments: args,
			MachineID: "mac",
			SessionID: "sess-grounding-1",
		})
		if res.IsError {
			t.Fatalf("inbox_suggest returned error: %+v", res)
		}

		savedRaw, ok, err := st.InboxItem(t.Context(), item.ID)
		if err != nil || !ok {
			t.Fatalf("load saved item: ok=%v err=%v", ok, err)
		}
		var saved assistant.InboxItem
		if err := json.Unmarshal(savedRaw, &saved); err != nil {
			t.Fatal(err)
		}
		if saved.Suggestion == nil || !saved.Suggestion.Handback {
			t.Fatalf("expected Handback=true on downgraded suggestion, got %+v", saved.Suggestion)
		}
		if strings.Contains(saved.Suggestion.Text, "INC-8812") || strings.Contains(saved.Suggestion.Note, "INC-8812") {
			t.Fatalf("downgraded suggestion leaked hallucinated ticket: %+v", saved.Suggestion)
		}
		if len(saved.Suggestion.Links) != 1 || saved.Suggestion.Links[0].URL != openURL {
			t.Fatalf("expected ONLY original card link preserved (hallucinated link dropped), got %+v", saved.Suggestion.Links)
		}
		if saved.Tier != assistant.TierAction {
			t.Fatalf("tier = %q, want action", saved.Tier)
		}
	})

	t.Run("P1-2 non-publish draft with active reply policy still returns HTTP 422 on ungrounded draft", func(t *testing.T) {
		policyCfg := w.InboxConfig{
			ReplyPolicy: &w.InboxReplyPolicyConfig{
				Enabled: true,
				Sources: []string{"chatconn"},
			},
		}
		respond := func(system, _ string) string {
			if strings.Contains(system, "routine_reply") {
				return `{"category":"routine_reply","reason":"routine"}`
			}
			return "收到，我马上排查 INC-8812"
		}
		svc, kbStore, st, capLLM := newDynamicDraftServiceHarness(t, "Alex", "zh-Hans", respond, policyCfg)
		seedItem(t, st, kbStore, "chatconn:oc_alert:6", nil)

		req := httptest.NewRequest(http.MethodPost, "/api/v1/inbox/chatconn:oc_alert:6/draft", strings.NewReader(`{}`))
		req.Header.Set(assistant.RoleHeader, "full")
		rec := httptest.NewRecorder()
		svc.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422 (must not return 200 handback text into quick-reply box); body=%s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "INC-8812") {
			t.Fatalf("422 error leaked hallucinated ticket: %s", rec.Body.String())
		}
		capLLM.mu.Lock()
		calls := capLLM.calls
		capLLM.mu.Unlock()
		if calls < 2 {
			t.Fatalf("expected reply-policy classifier + draft LLM calls, got %d", calls)
		}
		raw, ok, err := st.InboxItem(t.Context(), "chatconn:oc_alert:6")
		if err != nil || !ok {
			t.Fatalf("load saved item: ok=%v err=%v", ok, err)
		}
		var saved assistant.InboxItem
		if err := json.Unmarshal(raw, &saved); err != nil {
			t.Fatal(err)
		}
		if saved.Suggestion != nil {
			t.Fatalf("non-publish draft must not publish suggestion on 422, got %+v", saved.Suggestion)
		}

		// With publish_suggestion:true under the same active reply policy, it publishes a Handback suggestion and returns 200.
		reqPub := httptest.NewRequest(http.MethodPost, "/api/v1/inbox/chatconn:oc_alert:6/draft", strings.NewReader(`{"publish_suggestion":true}`))
		reqPub.Header.Set(assistant.RoleHeader, "full")
		recPub := httptest.NewRecorder()
		svc.ServeHTTP(recPub, reqPub)
		if recPub.Code != http.StatusOK {
			t.Fatalf("publish_suggestion=true status = %d, want 200; body=%s", recPub.Code, recPub.Body.String())
		}
		rawPub, ok, err := st.InboxItem(t.Context(), "chatconn:oc_alert:6")
		if err != nil || !ok {
			t.Fatalf("load published item: ok=%v err=%v", ok, err)
		}
		var savedPub assistant.InboxItem
		if err := json.Unmarshal(rawPub, &savedPub); err != nil {
			t.Fatal(err)
		}
		if savedPub.Suggestion == nil || !savedPub.Suggestion.Handback {
			t.Fatalf("expected published Handback suggestion, got %+v", savedPub.Suggestion)
		}
	})

	t.Run("P2-7 draft-agent user instruction grounds referenced ticket in inbox_suggest", func(t *testing.T) {
		svc, kbStore, st, _ := newDraftServiceHarness(t, "Alex", "zh-Hans", "", w.InboxConfig{})
		chatID := kb.ChatID("chatconn", "oc_alert")
		_ = kbStore.PutChat(&kb.Chat{ID: chatID, Source: "chatconn", Name: "Alert Room", Kind: "group"})
		item := assistant.InboxItem{
			ID:        "chatconn:oc_alert:7",
			Source:    "chatconn",
			Kind:      "bot",
			Title:     "服务告警通知卡片",
			Sender:    "AlertBot",
			Preview:   "服务告警通知卡片",
			Context:   "AlertBot: 服务告警通知卡片",
			Tier:      assistant.TierAction,
			Last:      "m7",
			StartedAt: now,
			UpdatedAt: now,
			Handoffs: []assistant.InboxHandoff{{
				MachineID:         "mac",
				SessionID:         "sess-draft-agent-7",
				At:                now,
				PendingSuggestion: true,
			}},
			Chain: []assistant.InboxChainEntry{{
				ID:     "c1",
				Kind:   assistant.ChainHandling,
				At:     now,
				Via:    assistant.ViaUser,
				Detail: "告诉对方 INC-9999 我已经在排查了",
				Link:   &assistant.InboxChainLink{Type: assistant.LinkSession, MachineID: "mac", SessionID: "sess-draft-agent-7"},
			}},
			Connector: &w.InboxConnector{
				Thread:                "chat:oc_alert",
				OpenURL:               openURL,
				CanReply:              true,
				ContentCoverage:       connectorwire.ContentCoveragePartial,
				ContentCoverageReason: "card_title_only",
			},
		}
		raw, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.PutInboxItem(t.Context(), item.ID, raw, now, nil); err != nil {
			t.Fatal(err)
		}

		args, _ := json.Marshal(map[string]any{
			"item": item.ID,
			"kind": "reply",
			"text": "收到，INC-9999 我已经在排查了",
			"note": "按用户起草要求回复",
		})
		res := svc.Tool(t.Context(), assistant.ToolCall{
			Name:      "inbox_suggest",
			Arguments: args,
			MachineID: "mac",
			SessionID: "sess-draft-agent-7",
		})
		if res.IsError {
			t.Fatalf("inbox_suggest returned error: %+v", res)
		}

		savedRaw, ok, err := st.InboxItem(t.Context(), item.ID)
		if err != nil || !ok {
			t.Fatalf("load saved item: ok=%v err=%v", ok, err)
		}
		var saved assistant.InboxItem
		if err := json.Unmarshal(savedRaw, &saved); err != nil {
			t.Fatal(err)
		}
		if saved.Suggestion == nil || saved.Suggestion.Handback {
			t.Fatalf("draft-agent user-instructed ticket should NOT be downgraded: %+v", saved.Suggestion)
		}
		if saved.Suggestion.Text != "收到，INC-9999 我已经在排查了" {
			t.Fatalf("suggestion text = %q", saved.Suggestion.Text)
		}
	})
}
