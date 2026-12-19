package fleetview

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestResolutionText(t *testing.T) {
	yes, no := true, false
	q := proto.Interaction{Kind: proto.IxQuestion, Questions: []proto.Question{{Question: "a"}, {Question: "b"}}}
	for _, c := range []struct {
		ix   proto.Interaction
		r    proto.Resolution
		want string
	}{
		{q, proto.Resolution{Answers: map[string]string{"a": "1", "b": "2"}}, "已回答：1；2"},
		{proto.Interaction{Kind: proto.IxPlan}, proto.Resolution{Approve: &yes, Mode: "acceptEdits"}, "已批准，自动接受编辑"},
		{proto.Interaction{Kind: proto.IxPlan}, proto.Resolution{Approve: &no, Feedback: "拆小点"}, "已打回：拆小点"},
		{proto.Interaction{Kind: proto.IxPermission}, proto.Resolution{Allow: &yes, Always: true}, "已允许（本会话不再问）"},
		{proto.Interaction{Kind: proto.IxPermission}, proto.Resolution{Allow: &no}, "已拒绝"},
		{proto.Interaction{}, proto.Resolution{Dismiss: true}, "已忽略"},
	} {
		if got := ResolutionText("", c.ix, c.r); got != c.want {
			t.Errorf("%+v: %q, want %q", c.r, got, c.want)
		}
	}
}

func TestResolutionTextPermissionSenderAndEdit(t *testing.T) {
	yes, no := true, false
	botKey := proto.SenderKey("feishu:bot")
	userKey := proto.SenderKey("feishu:user")
	ixWithSenders := proto.Interaction{
		Kind:          proto.IxPermission,
		ToolName:      "message_send",
		DefaultSender: botKey,
		EditableText:  "original draft",
		SenderOptions: []proto.SenderOption{
			{Key: botKey, Label: "Team Bot", Identity: proto.OutboundIdentityBot},
			{Key: userKey, Label: "Owner Account", Identity: proto.OutboundIdentityUser},
		},
	}
	ixDisabledDefault := proto.Interaction{
		Kind:          proto.IxPermission,
		ToolName:      "message_send",
		DefaultSender: botKey,
		SenderOptions: []proto.SenderOption{
			{Key: botKey, Label: "Team Bot", Identity: proto.OutboundIdentityBot, Disabled: true, UnavailableReason: "not in chat"},
			{Key: userKey, Label: "Owner Account", Identity: proto.OutboundIdentityUser},
		},
	}
	ixEmptyLabel := proto.Interaction{
		Kind:     proto.IxPermission,
		ToolName: "message_send",
		SenderOptions: []proto.SenderOption{
			{Key: botKey, Label: "", Identity: proto.OutboundIdentityBot},
		},
	}

	cases := []struct {
		name string
		lang i18n.Lang
		ix   proto.Interaction
		r    proto.Resolution
		want string
	}{
		{
			name: "zh allow selected sender",
			lang: i18n.ZhHans,
			ix:   ixWithSenders,
			r:    proto.Resolution{Allow: &yes, SelectedSender: botKey},
			want: "已允许 · Team Bot",
		},
		{
			name: "en allow selected sender and edited",
			lang: i18n.En,
			ix:   ixWithSenders,
			r:    proto.Resolution{Allow: &yes, SelectedSender: userKey, EditedText: "updated draft"},
			want: "Allowed (edited) · Owner Account",
		},
		{
			name: "ja allow selected sender and edited",
			lang: i18n.Ja,
			ix:   ixWithSenders,
			r:    proto.Resolution{Allow: &yes, SelectedSender: userKey, EditedText: "updated draft"},
			want: "許可済み（編集済み） · Owner Account",
		},
		{
			name: "zh allow edited without sender options",
			lang: i18n.ZhHans,
			ix:   proto.Interaction{Kind: proto.IxPermission, ToolName: "message_send", EditableText: "draft"},
			r:    proto.Resolution{Allow: &yes, EditedText: "edited draft"},
			want: "已允许（已编辑）",
		},
		{
			name: "zh allow omits selected sender falls back to enabled default",
			lang: i18n.ZhHans,
			ix:   ixWithSenders,
			r:    proto.Resolution{Allow: &yes},
			want: "已允许 · Team Bot",
		},
		{
			name: "zh allow omits selected sender does not echo disabled default",
			lang: i18n.ZhHans,
			ix:   ixDisabledDefault,
			r:    proto.Resolution{Allow: &yes},
			want: "已允许",
		},
		{
			name: "en empty option label falls back to sender key",
			lang: i18n.En,
			ix:   ixEmptyLabel,
			r:    proto.Resolution{Allow: &yes, SelectedSender: botKey},
			want: "Allowed · feishu:bot",
		},
		{
			name: "en deny with reason never echoes sender",
			lang: i18n.En,
			ix:   ixWithSenders,
			r:    proto.Resolution{Allow: &no, Message: "use another channel"},
			want: "Denied: use another channel",
		},
		{
			name: "ja deny with reason",
			lang: i18n.Ja,
			ix:   ixWithSenders,
			r:    proto.Resolution{Allow: &no, Message: "言い直して"},
			want: "拒否：言い直して",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := AnswerText(tc.lang, tc.ix, tc.r); got != tc.want {
				t.Fatalf("AnswerText(%q) = %q, want %q", tc.lang, got, tc.want)
			}
		})
	}
}

func TestInteractionTextIncludesSenderOptionsMetadata(t *testing.T) {
	ix := proto.Interaction{
		Kind:     proto.IxPermission,
		ToolName: "message_send",
		Summary:  "Send weekly update",
		SenderOptions: []proto.SenderOption{
			{
				Key:               "chat:bot",
				Label:             "Synthetic Bot",
				Detail:            "Project Channel",
				UnavailableReason: "Bot removed from channel",
				Hint:              "Replies as synthetic bot",
			},
		},
	}
	got := InteractionText(ix)
	for _, want := range []string{"Synthetic Bot", "Project Channel", "Bot removed from channel", "Replies as synthetic bot"} {
		if !strings.Contains(got, want) {
			t.Fatalf("InteractionText missing %q in %q", want, got)
		}
	}
}

func TestEndedTextAndNonAppliedSyntheticDismissReasons(t *testing.T) {
	for _, tc := range []struct {
		lang       i18n.Lang
		reason     string
		want       string
		notContain string
	}{
		{i18n.En, "stale", "Not applied (request is no longer current)", "Dismissed"},
		{i18n.ZhHans, "stale", "未执行（审批已失效）", "已忽略"},
		{i18n.Ja, "stale", "未実行（承認は失効しています）", "無視しました"},
		{i18n.En, "not_applied", "Not applied", "Dismissed"},
		{i18n.ZhHans, "not_applied", "未执行", "已忽略"},
		{i18n.Ja, "not_applied", "未実行", "無視しました"},
		{i18n.En, "caller_gone", "Not applied (caller stopped waiting)", "Dismissed"},
		{i18n.ZhHans, "caller_gone", "未执行（发起方已停止等待）", "已忽略"},
		{i18n.Ja, "caller_gone", "未実行（呼び出し元の待機が終了しました）", "無視しました"},
	} {
		t.Run(string(tc.lang)+"/"+tc.reason, func(t *testing.T) {
			gotAnswer := AnswerText(tc.lang, proto.Interaction{Kind: proto.IxPermission}, proto.Resolution{Dismiss: true, Reason: tc.reason})
			if gotAnswer != tc.want || strings.Contains(gotAnswer, tc.notContain) {
				t.Fatalf("AnswerText = %q, want %q (must not contain %q)", gotAnswer, tc.want, tc.notContain)
			}
			gotEnded := EndedText(tc.lang, tc.reason, "assistant-feishu_cards.already_handled")
			if gotEnded != tc.want {
				t.Fatalf("EndedText = %q, want %q", gotEnded, tc.want)
			}
		})
	}
	if got := EndedText(i18n.En, "failed", "assistant-feishu_cards.already_handled"); got != "Execution failed" {
		t.Fatalf("EndedText(failed) = %q", got)
	}
	if got := EndedText(i18n.En, "resolved", "assistant-feishu_cards.already_handled"); got != "Already handled" {
		t.Fatalf("EndedText(resolved) = %q", got)
	}

	dup := fmt.Errorf("not applied: %w", i18n.Err("assistant-outbound.already_delivered"))
	localized := EndedLocalized(i18n.ZhHans, EndedError(dup, "assistant-answered.ended_not_applied"), "ix_1", errors.New("no longer pending"))
	if localized == "" || strings.Contains(localized, "already_delivered") {
		t.Fatalf("EndedLocalized(already_delivered) = %q", localized)
	}
	raw := errors.New("internal store detail")
	if got := EndedLocalized(i18n.En, EndedError(raw, "assistant-answered.ended_stale"), "ix_1", errors.New("no longer pending")); got != "Not applied (request is no longer current)" {
		t.Fatalf("EndedLocalized(fallback) = %q", got)
	}
}

func TestEndedReasonMeta(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     string
		kept       *proto.Resolution
		wantCode   string
		wantReason string
		wantKey    string
	}{
		{"stale", "cancelled", &proto.Resolution{Dismiss: true, Reason: "stale"}, "approval_stale", "stale", "assistant-answered.ended_stale"},
		{"not_applied", "cancelled", &proto.Resolution{Dismiss: true, Reason: "not_applied"}, "approval_not_applied", "not_applied", "assistant-answered.ended_not_applied"},
		{"caller_gone", "cancelled", &proto.Resolution{Dismiss: true, Reason: "caller_gone"}, "approval_cancelled", "caller_gone", "assistant-answered.ended_caller_gone"},
		{"plain_dismiss", "dismissed", &proto.Resolution{Dismiss: true}, "", "", ""},
		{"cancelled_without_reason", "cancelled", &proto.Resolution{Dismiss: true}, "", "", ""},
		{"question_cancel", "cancelled", &proto.Resolution{Cancel: true}, "", "", ""},
		{"non_owner_answered_by", "cancelled", &proto.Resolution{Dismiss: true, Reason: "stale", AnsweredBy: proto.AnsweredByTerminal}, "", "", ""},
		{"nil_resolution", "expired", nil, "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, reason, key := EndedReasonMeta(tc.status, tc.kept)
			if code != tc.wantCode || reason != tc.wantReason || key != tc.wantKey {
				t.Fatalf("EndedReasonMeta(%q, %+v) = (%q, %q, %q), want (%q, %q, %q)",
					tc.status, tc.kept, code, reason, key, tc.wantCode, tc.wantReason, tc.wantKey)
			}
		})
	}
}
