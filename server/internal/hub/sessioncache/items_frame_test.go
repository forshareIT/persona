package sessioncache

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

type decodedItemsFrame struct {
	Type           string       `json:"type"`
	MachineID      string       `json:"machine_id"`
	SessionID      string       `json:"session_id"`
	Items          []proto.Item `json:"items"`
	History        string       `json:"history"`
	FromSeq        *int         `json:"from_seq"`
	ToSeq          *int         `json:"to_seq"`
	CommittedToSeq *int         `json:"committed_to_seq"`
	Backlog        bool         `json:"backlog"`
	Partial        bool         `json:"partial"`
	Fallback       bool         `json:"fallback"`
	Stale          bool         `json:"stale"`
	HasMore        *bool        `json:"has_more"`
	MoreAfter      bool         `json:"more_after"`
	BatchMore      bool         `json:"batch_more"`
}

func decodeItemsFrame(t *testing.T, raw []byte) decodedItemsFrame {
	t.Helper()
	var f decodedItemsFrame
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("unmarshal items frame: %v", err)
	}
	return f
}

func TestMarshalItemsFramesSplitsOverBudget(t *testing.T) {
	items := make([]proto.Item, 20)
	for i := range items {
		items[i] = proto.Item{
			ID:   fmt.Sprintf("m#%d", i+1),
			Seq:  100 + i + 1,
			Role: "assistant",
			Kind: proto.KindText,
			Text: strings.Repeat("a", 500),
		}
	}
	hasMore := true
	toSeq := 125 // trailing non-item lines after seq 120
	const budget = 2048

	frames, err := MarshalItemsFramesWithBudget(
		NewItemsFrameOpts("m1", "s1", items, NewSpan("h1", nil, &toSeq, nil), nil).
			WithDelivery(true, true, true, false).
			WithPaging(&hasMore, true, false),
		budget,
	)
	if err != nil {
		t.Fatalf("MarshalItemsFramesWithBudget: %v", err)
	}
	if len(frames) < 4 {
		t.Fatalf("expected >=4 split frames, got %d", len(frames))
	}

	var got []proto.Item
	var prevTo int
	for i, raw := range frames {
		if len(raw) > budget {
			t.Fatalf("frame %d size %d exceeds budget %d", i, len(raw), budget)
		}
		f := decodeItemsFrame(t, raw)
		if f.Type != "items" || f.MachineID != "m1" || f.SessionID != "s1" || !f.Backlog || !f.Partial || !f.Fallback || f.History != "h1" {
			t.Fatalf("frame %d metadata mismatch: %+v", i, f)
		}
		if i == 0 {
			if f.HasMore == nil || !*f.HasMore {
				t.Fatalf("first frame must carry has_more=true, got %v", f.HasMore)
			}
			if f.FromSeq != nil {
				t.Fatalf("first frame of initial backlog must omit from_seq, got %v", *f.FromSeq)
			}
		} else {
			if f.HasMore != nil {
				t.Fatalf("continuation frame %d must omit has_more, got %v", i, *f.HasMore)
			}
			if f.FromSeq == nil || *f.FromSeq != prevTo {
				t.Fatalf("continuation frame %d from_seq=%v, want %d", i, f.FromSeq, prevTo)
			}
		}
		if i == len(frames)-1 {
			if !f.MoreAfter {
				t.Fatalf("last frame must carry more_after=true")
			}
			if f.ToSeq == nil || *f.ToSeq != toSeq {
				t.Fatalf("last frame to_seq=%v, want %d", f.ToSeq, toSeq)
			}
		} else {
			if f.MoreAfter {
				t.Fatalf("non-last frame %d must not set more_after", i)
			}
			if f.ToSeq == nil {
				t.Fatalf("frame %d missing to_seq", i)
			}
			prevTo = *f.ToSeq
		}
		got = append(got, f.Items...)
	}
	if len(got) != len(items) {
		t.Fatalf("got %d items across frames, want %d", len(got), len(items))
	}
	for i := range items {
		if got[i].ID != items[i].ID || got[i].Seq != items[i].Seq {
			t.Fatalf("item %d mismatch: got (%s,%d) want (%s,%d)", i, got[i].ID, got[i].Seq, items[i].ID, items[i].Seq)
		}
	}
}

func TestMarshalItemsFramesSingleOversizedItem(t *testing.T) {
	items := []proto.Item{
		{ID: "i1", Seq: 1, Role: "assistant", Kind: proto.KindText, Text: strings.Repeat("x", 200)},
		{ID: "i2", Seq: 2, Role: "assistant", Kind: proto.KindText, Text: strings.Repeat("y", 4096)},
		{ID: "i3", Seq: 3, Role: "assistant", Kind: proto.KindText, Text: strings.Repeat("z", 200)},
	}
	from, to := 0, 3
	const budget = 1024

	frames, err := MarshalItemsFramesWithBudget(
		NewItemsFrameOpts("m1", "s1", items, NewSpan("h1", &from, &to, nil), nil),
		budget,
	)
	if err != nil {
		t.Fatalf("MarshalItemsFramesWithBudget: %v", err)
	}
	if len(frames) != 3 {
		t.Fatalf("expected 3 frames (normal, oversized single, normal), got %d", len(frames))
	}
	if len(frames[0]) > budget || len(frames[2]) > budget {
		t.Fatalf("normal frames exceeded budget: f0=%d f2=%d budget=%d", len(frames[0]), len(frames[2]), budget)
	}
	f0, f1, f2 := decodeItemsFrame(t, frames[0]), decodeItemsFrame(t, frames[1]), decodeItemsFrame(t, frames[2])
	if len(f0.Items) != 1 || f0.Items[0].ID != "i1" || len(f1.Items) != 1 || f1.Items[0].ID != "i2" || len(f2.Items) != 1 || f2.Items[0].ID != "i3" {
		t.Fatalf("unexpected split items: %v / %v / %v", f0.Items, f1.Items, f2.Items)
	}
	if f0.FromSeq == nil || *f0.FromSeq != 0 || f0.ToSeq == nil || *f0.ToSeq != 1 ||
		f1.FromSeq == nil || *f1.FromSeq != 1 || f1.ToSeq == nil || *f1.ToSeq != 2 ||
		f2.FromSeq == nil || *f2.FromSeq != 2 || f2.ToSeq == nil || *f2.ToSeq != 3 {
		t.Fatalf("non-contiguous spans: f0=(%v,%v) f1=(%v,%v) f2=(%v,%v)", f0.FromSeq, f0.ToSeq, f1.FromSeq, f1.ToSeq, f2.FromSeq, f2.ToSeq)
	}
}

func TestMarshalItemsFramesEmptyAndSmallFastPath(t *testing.T) {
	from, to := 8, 10
	frames, err := MarshalItemsFrames(
		NewItemsFrameOpts("m1", "s1", nil, NewSpan("h1", &from, &to, nil), nil),
	)
	if err != nil {
		t.Fatalf("MarshalItemsFrames: %v", err)
	}
	if len(frames) != 1 {
		t.Fatalf("expected 1 frame for empty items, got %d", len(frames))
	}
	f := decodeItemsFrame(t, frames[0])
	if len(f.Items) != 0 || f.FromSeq == nil || *f.FromSeq != 8 || f.ToSeq == nil || *f.ToSeq != 10 {
		t.Fatalf("unexpected empty advance frame: %+v", f)
	}
}

func TestOversizedRewriteDowngradePreservesIncrementalSmallInitialAndBacklog(t *testing.T) {
	payload := strings.Repeat("y", 16<<10)
	oversized := make([]proto.Item, 200)
	for i := range oversized {
		oversized[i] = proto.Item{
			ID:   fmt.Sprintf("it#%d", i+1),
			Seq:  100 + i + 1,
			Role: "assistant",
			Kind: proto.KindText,
			Text: payload,
		}
	}

	// 1. Oversized incremental push (from_seq > 0) must still split and deliver every item.
	fromInc, toInc := 100, 300
	frames, downgraded, err := MarshalItemsFramesWithLimits(
		NewItemsFrameOpts("m1", "s1", oversized, NewSpan("h1", &fromInc, &toInc, nil), nil),
		WSItemsFrameBudgetBytes, WSRewriteBroadcastMaxBytes, WSRewriteBroadcastMaxFrames,
	)
	if err != nil {
		t.Fatalf("incremental marshal failed: %v", err)
	}
	if downgraded || len(frames) < 5 {
		t.Fatalf("incremental push must split without downgrading: downgraded=%v frames=%d", downgraded, len(frames))
	}
	count := 0
	for _, raw := range frames {
		count += len(decodeItemsFrame(t, raw).Items)
	}
	if count != len(oversized) {
		t.Fatalf("incremental push delivered %d items, want %d", count, len(oversized))
	}

	// 2. Small from_seq=0 initial push stays inline in a single frame.
	small := []proto.Item{
		{ID: "u1", Seq: 1, Role: "user", Kind: proto.KindText, Text: "Hello"},
		{ID: "a1", Seq: 2, Role: "assistant", Kind: proto.KindText, Text: "Hi there"},
	}
	fromZero, toSmall := 0, 2
	frames, downgraded, err = MarshalItemsFramesWithLimits(
		NewItemsFrameOpts("m1", "s1", small, NewSpan("h1", &fromZero, &toSmall, nil), nil),
		WSItemsFrameBudgetBytes, WSRewriteBroadcastMaxBytes, WSRewriteBroadcastMaxFrames,
	)
	if err != nil || downgraded || len(frames) != 1 {
		t.Fatalf("small initial push: err=%v downgraded=%v frames=%d", err, downgraded, len(frames))
	}
	if got := decodeItemsFrame(t, frames[0]); len(got.Items) != 2 || got.FromSeq == nil || *got.FromSeq != 0 {
		t.Fatalf("small initial push altered: %+v", got)
	}

	// 3. Oversized backlog response (backlog=true) must never downgrade even with from_seq=0.
	hasMore := true
	frames, downgraded, err = MarshalItemsFramesWithLimits(
		NewItemsFrameOpts("m1", "s1", oversized, NewSpan("h1", &fromZero, &toInc, nil), nil).
			WithDelivery(true, false, false, false).
			WithPaging(&hasMore, false, false),
		WSItemsFrameBudgetBytes, WSRewriteBroadcastMaxBytes, WSRewriteBroadcastMaxFrames,
	)
	if err != nil || downgraded || len(frames) < 5 {
		t.Fatalf("backlog must split without downgrading: err=%v downgraded=%v frames=%d", err, downgraded, len(frames))
	}

	// 4. Oversized from_seq=0 push without a history token cannot trigger history-changed reload, so it must split normally.
	frames, downgraded, err = MarshalItemsFramesWithLimits(
		NewItemsFrameOpts("m1", "s1", oversized, NewSpan("", &fromZero, &toInc, nil), nil),
		WSItemsFrameBudgetBytes, WSRewriteBroadcastMaxBytes, WSRewriteBroadcastMaxFrames,
	)
	if err != nil || downgraded || len(frames) < 5 {
		t.Fatalf("history-less push must not downgrade: err=%v downgraded=%v frames=%d", err, downgraded, len(frames))
	}

	// 5. Frame-count cap alone downgrades a from_seq=0 rewrite broadcast that splits into > maxRewriteFrames.
	manySmall := make([]proto.Item, 10)
	for i := range manySmall {
		manySmall[i] = proto.Item{ID: fmt.Sprintf("f#%d", i+1), Seq: i + 1, Role: "assistant", Kind: proto.KindText, Text: strings.Repeat("z", 600)}
	}
	toMany := 10
	frames, downgraded, err = MarshalItemsFramesWithLimits(
		NewItemsFrameOpts("m1", "s1", manySmall, NewSpan("h-cap", &fromZero, &toMany, nil), nil),
		1024, 1<<20, 4,
	)
	if err != nil || !downgraded || len(frames) != 1 {
		t.Fatalf("frame-count cap should downgrade to 1 reset frame: err=%v downgraded=%v frames=%d", err, downgraded, len(frames))
	}
	f := decodeItemsFrame(t, frames[0])
	if len(f.Items) != 0 || f.History != "h-cap" || f.FromSeq == nil || *f.FromSeq != 10 || f.ToSeq == nil || *f.ToSeq != 10 {
		t.Fatalf("unexpected frame-cap reset frame: %+v", f)
	}
}

func TestMarshalItemsFramesPreservesCommittedToSeqAcrossSplit(t *testing.T) {
	items := make([]proto.Item, 6)
	for i := range items {
		items[i] = proto.Item{
			ID:   fmt.Sprintf("live#%d", i+1),
			Seq:  i + 1,
			Role: "assistant",
			Kind: proto.KindText,
			Text: strings.Repeat("x", 600),
		}
	}
	to := 6
	for _, want := range []int{0, 2} {
		committed := want
		frames, err := MarshalItemsFramesWithBudget(
			NewItemsFrameOpts("m1", "s1", items, NewSpan("h1", nil, &to, nil), &committed).
				WithDelivery(true, false, false, false),
			1600,
		)
		if err != nil {
			t.Fatalf("MarshalItemsFramesWithBudget(committed=%d): %v", want, err)
		}
		if len(frames) < 2 {
			t.Fatalf("expected split into >=2 frames, got %d", len(frames))
		}
		for i, raw := range frames {
			f := decodeItemsFrame(t, raw)
			if f.CommittedToSeq == nil || *f.CommittedToSeq != want {
				t.Fatalf("chunk %d committed_to_seq = %v, want %d", i, f.CommittedToSeq, want)
			}
			wantBatchMore := i < len(frames)-1
			if f.BatchMore != wantBatchMore {
				t.Fatalf("chunk %d batch_more = %v, want %v", i, f.BatchMore, wantBatchMore)
			}
			if f.MoreAfter {
				t.Fatalf("chunk %d unexpectedly set more_after", i)
			}
		}
	}

	// Splitting an intermediate batch (batchMore == true) keeps batch_more=true on every chunk including the last,
	// while never setting more_after.
	from, toSplit := 40, 44
	committed := 40
	splitBatch, err := MarshalItemsFramesWithBudget(
		NewItemsFrameOpts("m1", "s1", items[:4], NewSpan("h1", &from, &toSplit, nil), &committed).
			WithPaging(nil, false, true),
		1600,
	)
	if err != nil {
		t.Fatalf("MarshalItemsFramesWithBudget(batchMore=true): %v", err)
	}
	if len(splitBatch) < 2 {
		t.Fatalf("expected >=2 chunks, got %d", len(splitBatch))
	}
	for i, raw := range splitBatch {
		f := decodeItemsFrame(t, raw)
		if !f.BatchMore || f.MoreAfter {
			t.Fatalf("chunk %d flags: batch_more=%v more_after=%v, want true/false", i, f.BatchMore, f.MoreAfter)
		}
		if f.CommittedToSeq == nil || *f.CommittedToSeq != committed {
			t.Fatalf("chunk %d committed_to_seq = %v, want %d", i, f.CommittedToSeq, committed)
		}
	}
}

func TestMarshalItemsFramesKeepsSameSeqBlocksTogetherWhenPossible(t *testing.T) {
	// Budget fits ~2 items of 600 bytes (~1550 bytes), so greedy byte splitting would cut between 41#0 and 41#1.
	// Seq-boundary backoff must emit [40#0], [41#0, 41#1], [42#0] instead of splitting seq 41 across frames.
	from, to, committed := 39, 42, 40
	items := []proto.Item{
		{ID: "40#0", Seq: 40, Role: "assistant", Kind: proto.KindText, Text: strings.Repeat("a", 600)},
		{ID: "41#0", Seq: 41, Role: "assistant", Kind: proto.KindThinking, Text: strings.Repeat("b", 600)},
		{ID: "41#1", Seq: 41, Role: "assistant", Kind: proto.KindText, Text: strings.Repeat("c", 600)},
		{ID: "42#0", Seq: 42, Role: "assistant", Kind: proto.KindText, Text: strings.Repeat("d", 600)},
	}
	frames, err := MarshalItemsFramesWithBudget(
		NewItemsFrameOpts("m1", "s1", items, NewSpan("h1", &from, &to, nil), &committed),
		1850,
	)
	if err != nil {
		t.Fatalf("MarshalItemsFramesWithBudget: %v", err)
	}
	if len(frames) != 3 {
		t.Fatalf("got %d frames, want 3 ([40#0], [41#0,41#1], [42#0])", len(frames))
	}
	f0 := decodeItemsFrame(t, frames[0])
	f1 := decodeItemsFrame(t, frames[1])
	f2 := decodeItemsFrame(t, frames[2])
	if len(f0.Items) != 1 || f0.Items[0].ID != "40#0" || !f0.BatchMore || f0.ToSeq == nil || *f0.ToSeq != 40 {
		t.Fatalf("frame 0 = %+v, want [40#0] to=40 batch_more=true", f0)
	}
	if len(f1.Items) != 2 || f1.Items[0].ID != "41#0" || f1.Items[1].ID != "41#1" || !f1.BatchMore || f1.FromSeq == nil || *f1.FromSeq != 40 || f1.ToSeq == nil || *f1.ToSeq != 41 {
		t.Fatalf("frame 1 = %+v, want [41#0,41#1] 40..41 batch_more=true", f1)
	}
	if len(f2.Items) != 1 || f2.Items[0].ID != "42#0" || f2.BatchMore || f2.FromSeq == nil || *f2.FromSeq != 41 || f2.ToSeq == nil || *f2.ToSeq != 42 {
		t.Fatalf("frame 2 = %+v, want [42#0] 41..42 batch_more=false", f2)
	}

	// When a single seq alone exceeds the frame budget, splitting inside that seq still makes progress with batch_more.
	singleSeq := []proto.Item{
		{ID: "41#0", Seq: 41, Role: "assistant", Kind: proto.KindThinking, Text: strings.Repeat("b", 1200)},
		{ID: "41#1", Seq: 41, Role: "assistant", Kind: proto.KindText, Text: strings.Repeat("c", 1200)},
	}
	from40, to41 := 40, 41
	splitSingle, err := MarshalItemsFramesWithBudget(
		NewItemsFrameOpts("m1", "s1", singleSeq, NewSpan("h1", &from40, &to41, nil), &committed),
		1850,
	)
	if err != nil {
		t.Fatalf("MarshalItemsFramesWithBudget(oversized single seq): %v", err)
	}
	if len(splitSingle) != 2 {
		t.Fatalf("got %d frames for oversized single seq, want 2", len(splitSingle))
	}
	s0, s1 := decodeItemsFrame(t, splitSingle[0]), decodeItemsFrame(t, splitSingle[1])
	if len(s0.Items) != 1 || s0.Items[0].ID != "41#0" || !s0.BatchMore {
		t.Fatalf("single-seq chunk 0 = %+v, want [41#0] batch_more=true", s0)
	}
	if len(s1.Items) != 1 || s1.Items[0].ID != "41#1" || s1.BatchMore {
		t.Fatalf("single-seq chunk 1 = %+v, want [41#1] batch_more=false", s1)
	}
}
