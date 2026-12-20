package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"maps"
	"strings"
	"sync"
	"testing"

	"github.com/coder/websocket"

	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

func TestBoundedSocketWritesOversizedItemSnapshotAsPageRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := &client{out: make(chan []byte, 2), urlFeatures: map[string]bool{"ws_snapshot_pages_v1": true}}
	socket := &heartbeatSocket{writes: make(chan []byte, 2)}
	done := make(chan error, 1)
	go func() { done <- client.writeWS(ctx, socket, func(heartbeatConfig) {}) }()
	makeFrame := func(size int) []byte {
		payload, err := json.Marshal(map[string]any{"type": "items", "machine_id": "m", "session_id": "s",
			"items": []map[string]any{{"id": "item", "text": strings.Repeat("a", size)}}, "event_seq": 51})
		if err != nil {
			t.Fatal(err)
		}
		return payload
	}
	small := makeFrame(512 << 10)
	client.out <- small
	if written := <-socket.writes; !bytes.Equal(written, small) {
		t.Fatal("an ordinary snapshot changed")
	}
	client.out <- makeFrame(4 << 20)
	written := <-socket.writes
	cancel()
	<-done
	if len(written) > 1024 {
		t.Fatalf("expected a small page invalidation, wrote %d bytes", len(written))
	}
	var hint map[string]any
	if err := json.Unmarshal(written, &hint); err != nil || hint["type"] != "error" ||
		hint["code"] != "ws_items_page_required" || hint["session_id"] != "s" || hint["machine_id"] != "m" || hint["event_seq"] != 51.0 {
		t.Fatalf("invalid page hint: %s", written)
	}
}

func TestSocketRecoveryHintWireFields(t *testing.T) {
	paged := &client{urlFeatures: map[string]bool{featureSnapshotPages: true}}
	padding := bytes.Repeat([]byte(" "), socketFrameBytes)
	for _, tc := range []struct {
		name, frame, code string
		fields            map[string]any
	}{
		{"items", `{"type":"items","machine_id":"m","session_id":"s","event_seq":51}`, "ws_items_page_required", map[string]any{"machine_id": "m", "session_id": "s", "event_seq": 51.0}},
		{"sessions", `{"type":"sessions_list","machine_id":"m","session_id":"` + strings.Repeat("s", 4097) + `"}`, "ws_sessions_page_required", map[string]any{"machine_id": "m"}},
		{"hello", `{"type":"hello","event_seq":-1}`, "ws_hello_too_large", nil},
		{"unknown", `{"type":"future","machine_id":"` + strings.Repeat("m", 1025) + `","session_id":"s"}`, "ws_frame_unavailable", nil},
		{"no machine", `{"type":"delta","session_id":"s"}`, "ws_items_page_required", nil},
		{"malformed", `{"type":"items","machine_id":"m","event_seq":"invalid"}`, "ws_frame_unavailable", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frame := append(padding, tc.frame...)
			want := map[string]any{"type": "error", "code": tc.code, "retryable": false}
			maps.Copy(want, tc.fields)
			var got map[string]any
			if err := json.Unmarshal(paged.boundedSocketFrame(frame), &got); err != nil || !maps.Equal(got, want) {
				t.Fatalf("got %v (%v), want %v", got, err, want)
			}
			if !bytes.Equal((&client{}).boundedSocketFrame(frame), frame) {
				t.Fatal("legacy socket changed the original frame")
			}
		})
	}
}

type decodedItemsFrame struct {
	Type           string       `json:"type"`
	MachineID      string       `json:"machine_id"`
	SessionID      string       `json:"session_id"`
	Items          []proto.Item `json:"items"`
	Backlog        bool         `json:"backlog"`
	Partial        bool         `json:"partial"`
	Fallback       bool         `json:"fallback"`
	HasMore        *bool        `json:"has_more"`
	MoreAfter      bool         `json:"more_after"`
	BatchMore      bool         `json:"batch_more"`
	History        string       `json:"history"`
	FromSeq        *int         `json:"from_seq"`
	ToSeq          *int         `json:"to_seq"`
	CommittedToSeq *int         `json:"committed_to_seq"`
}

func decodeItemsFrame(t *testing.T, raw []byte) decodedItemsFrame {
	t.Helper()
	var f decodedItemsFrame
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("unmarshal items frame: %v", err)
	}
	return f
}

func TestSendBacklogAndItemsToSubscribersSplitLargeFrames(t *testing.T) {
	// 80 items * ~16 KiB each ~= 1.28 MiB > 512 KiB budget -> must split into >=3 frames.
	largeItems := make([]proto.Item, 80)
	payload := strings.Repeat("w", 16<<10)
	for i := range largeItems {
		largeItems[i] = proto.Item{
			ID:   fmt.Sprintf("big#%d", i+1),
			Seq:  i + 1,
			Role: "assistant",
			Kind: proto.KindText,
			Text: payload,
		}
	}

	// 1. itemsToSubscribers
	cSub := &client{out: make(chan []byte, 32), subs: map[[2]string]bool{{"m1", "s1"}: true}}
	h := &Hub{clients: map[*client]struct{}{cSub: {}}}
	from, to := 0, len(largeItems)
	h.itemsToSubscribers("m1", "s1", largeItems, itemSpan{History: "h1", FromSeq: &from, ToSeq: &to}, true, false)
	if len(cSub.out) < 3 {
		t.Fatalf("itemsToSubscribers queued %d frames, want >=3", len(cSub.out))
	}
	seen := 0
	var lastFrame decodedItemsFrame
	for len(cSub.out) > 0 {
		raw := <-cSub.out
		if len(raw) > wsItemsFrameBudgetBytes {
			t.Fatalf("itemsToSubscribers frame size %d exceeds budget %d", len(raw), wsItemsFrameBudgetBytes)
		}
		lastFrame = decodeItemsFrame(t, raw)
		if len(cSub.out) > 0 && lastFrame.MoreAfter {
			t.Fatal("intermediate itemsToSubscribers frame set more_after")
		}
		seen += len(lastFrame.Items)
	}
	if seen != len(largeItems) || !lastFrame.MoreAfter {
		t.Fatalf("itemsToSubscribers delivered %d items (more_after=%v), want %d (true)", seen, lastFrame.MoreAfter, len(largeItems))
	}

	// 2. sendBacklog (since == 0)
	ctx, cancel := context.WithCancel(context.Background())
	h2nR, h2nW := io.Pipe()
	n2hR, n2hW := io.Pipe()
	hubSide := rpc.New("h", h2nW)
	nodeSide := rpc.New("n", n2hW)
	nodeSide.OnRequest = func(_ context.Context, method string, _ json.RawMessage) (any, error) {
		if method != "session.items" {
			return nil, fmt.Errorf("unexpected method %s", method)
		}
		return map[string]any{
			"items":    largeItems,
			"has_more": true,
			"history":  "h1",
			"to_seq":   len(largeItems),
		}, nil
	}
	go func() { _ = hubSide.Serve(ctx, n2hR) }()
	go func() { _ = nodeSide.Serve(ctx, h2nR) }()
	t.Cleanup(func() { cancel(); _ = h2nW.Close(); _ = n2hW.Close() })

	m := newMachine(&Hub{}, MachineConfig{ID: "m1", Name: "m1"})
	m.peer = hubSide
	cBacklog := &client{out: make(chan []byte, 32), subs: map[[2]string]bool{}}
	(&Hub{}).sendBacklog(context.Background(), cBacklog, m, "s1", 0)
	if len(cBacklog.out) < 3 {
		t.Fatalf("sendBacklog queued %d frames, want >=3", len(cBacklog.out))
	}
	seen = 0
	idx := 0
	for len(cBacklog.out) > 0 {
		raw := <-cBacklog.out
		if len(raw) > wsItemsFrameBudgetBytes {
			t.Fatalf("sendBacklog frame %d size %d exceeds budget %d", idx, len(raw), wsItemsFrameBudgetBytes)
		}
		f := decodeItemsFrame(t, raw)
		if idx == 0 && (f.HasMore == nil || !*f.HasMore) {
			t.Fatal("first sendBacklog frame missing has_more=true")
		}
		if idx > 0 && f.HasMore != nil {
			t.Fatalf("continuation sendBacklog frame %d unexpectedly set has_more", idx)
		}
		seen += len(f.Items)
		idx++
	}
	if seen != len(largeItems) {
		t.Fatalf("sendBacklog delivered %d items, want %d", seen, len(largeItems))
	}
}

type stubWSWriter struct {
	mu      sync.Mutex
	written [][]byte
	onWrite func()
}

func (s *stubWSWriter) Write(_ context.Context, _ websocket.MessageType, b []byte) error {
	s.mu.Lock()
	s.written = append(s.written, append([]byte(nil), b...))
	fn := s.onWrite
	s.mu.Unlock()
	if fn != nil {
		fn()
	}
	return nil
}

func (s *stubWSWriter) Ping(_ context.Context) error { return nil }

func TestWriteWSWarnsOversizedFrameWithoutLeakingBody(t *testing.T) {
	var buf bytes.Buffer
	var bufMu sync.Mutex
	logger := log.New(writerFunc(func(p []byte) (int, error) {
		bufMu.Lock()
		defer bufMu.Unlock()
		return buf.Write(p)
	}), "", 0)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	h := &Hub{logger: logger}
	c := &client{
		hub:  h,
		out:  make(chan []byte, 4),
		meta: clientMeta{updates: make(chan heartbeatConfig), done: ctx.Done()},
	}

	const secretBody = "SENSITIVE_PRIVATE_TRANSCRIPT_PAYLOAD_DO_NOT_LOG"
	smallFrame, _ := json.Marshal(map[string]any{
		"type":       "items",
		"machine_id": "m-small",
		"session_id": "s-small",
		"items":      []map[string]any{{"text": secretBody}},
	})
	largeFrame, _ := json.Marshal(map[string]any{
		"type":       "items",
		"machine_id": "m-big",
		"session_id": "s-big",
		"items":      []map[string]any{{"text": secretBody + strings.Repeat("x", wsLargeFrameWarnBytes)}},
	})

	c.out <- smallFrame
	c.out <- largeFrame

	writes := 0
	doneWriting := make(chan struct{})
	w := &stubWSWriter{onWrite: func() {
		writes++
		if writes == 2 {
			close(doneWriting)
		}
	}}

	errCh := make(chan error, 1)
	go func() {
		errCh <- c.writeWS(ctx, w, func(heartbeatConfig) {})
	}()

	<-doneWriting
	cancel()
	<-errCh

	bufMu.Lock()
	logged := buf.String()
	bufMu.Unlock()

	if strings.Contains(logged, "m-small") {
		t.Fatalf("small frame should not trigger oversized warning, got logs: %s", logged)
	}
	if !strings.Contains(logged, "m-big") || !strings.Contains(logged, "s-big") {
		t.Fatalf("expected an oversized frame warning naming its session, got logs: %q", logged)
	}
	if strings.Contains(logged, secretBody) {
		t.Fatalf("oversized frame warning leaked message body: %q", logged)
	}
}

func TestItemsToSubscribersDowngradesOversizedRewriteBroadcast(t *testing.T) {
	// 200 items * 16 KiB ~= 3.2 MiB > wsRewriteBroadcastMaxBytes (2 MiB).
	// A non-backlog from_seq=0 rewrite broadcast with a history token must be downgraded to
	// a single lightweight history-reset frame so subsequent sessions updates are not blocked.
	const secretBody = "SENSITIVE_REWRITE_TRANSCRIPT_DO_NOT_LOG"
	payload := secretBody + strings.Repeat("x", 16<<10)
	oversized := make([]proto.Item, 200)
	for i := range oversized {
		oversized[i] = proto.Item{
			ID:   fmt.Sprintf("rw#%d", i+1),
			Seq:  i + 1,
			Role: "assistant",
			Kind: proto.KindText,
			Text: payload,
		}
	}

	var logBuf bytes.Buffer
	logger := log.New(&logBuf, "", 0)
	cSub := &client{out: make(chan []byte, 32), subs: map[[2]string]bool{{"m1", "s1"}: true}}
	h := &Hub{logger: logger, clients: map[*client]struct{}{cSub: {}}}

	from, to := 0, len(oversized)
	h.itemsToSubscribers("m1", "s1", oversized, itemSpan{History: "h-new", FromSeq: &from, ToSeq: &to}, true, false)
	sessionsFrame := []byte(`{"type":"sessions","machine_id":"m1","sessions":[{"session_id":"s1","status":"done"}]}`)
	if !cSub.queue(sessionsFrame) {
		t.Fatal("failed to queue sessions status frame behind downgraded rewrite")
	}

	if got := len(cSub.out); got != 2 {
		t.Fatalf("expected 2 queued frames (1 lightweight reset + 1 sessions), got %d", got)
	}
	resetRaw := <-cSub.out
	if len(resetRaw) > 512 {
		t.Fatalf("downgraded history-reset frame unexpectedly large: %d bytes", len(resetRaw))
	}
	reset := decodeItemsFrame(t, resetRaw)
	if reset.Type != "items" || reset.MachineID != "m1" || reset.SessionID != "s1" ||
		len(reset.Items) != 0 || reset.History != "h-new" ||
		reset.FromSeq == nil || *reset.FromSeq != to ||
		reset.ToSeq == nil || *reset.ToSeq != to ||
		reset.MoreAfter || reset.Backlog || reset.HasMore != nil {
		t.Fatalf("unexpected downgraded reset frame: %+v", reset)
	}
	nextRaw := <-cSub.out
	if !bytes.Equal(nextRaw, sessionsFrame) {
		t.Fatalf("expected sessions frame immediately behind reset, got %s", string(nextRaw))
	}

	logged := logBuf.String()
	if logged == "" {
		t.Fatal("the downgrade was not logged")
	}
	if strings.Contains(logged, secretBody) {
		t.Fatalf("downgrade warning leaked transcript body: %q", logged)
	}
}

// A whole session list over the threshold says how many rows it has and which row is biggest, without the rows'
// content: whether many rows or a few big ones made it big.
func TestOversizedSessionsFrameNamesRowsAndLargestRow(t *testing.T) {
	var buf bytes.Buffer
	c := &client{hub: &Hub{logger: log.New(&buf, "", 0)}}
	const secret = "PRIVATE_LAST_TEXT_DO_NOT_LOG"
	rows := []map[string]any{}
	for i := range 300 {
		rows = append(rows, map[string]any{"session_id": fmt.Sprintf("s-%d", i), "last_text": secret + strings.Repeat("x", 100)})
	}
	rows = append(rows, map[string]any{"session_id": "s-big", "last_text": strings.Repeat("y", 4000)})
	frame, _ := json.Marshal(map[string]any{"type": "sessions", "machine_id": "m-list", "sessions": rows})
	c.warnOversizedFrameAt(frame, len(frame)/2)
	logged := buf.String()
	for _, want := range []string{`type="sessions"`, `machine_id="m-list"`, "rows=301", `largest_row_session_id="s-big"`, "largest_row_bytes=40"} {
		if !strings.Contains(logged, want) {
			t.Fatalf("warning lacks %s: %q", want, logged)
		}
	}
	if strings.Contains(logged, secret) {
		t.Fatalf("warning leaked a row's content: %q", logged)
	}
	buf.Reset()
	c.warnOversizedFrameAt(frame, len(frame)+1)
	if buf.Len() != 0 {
		t.Fatalf("a frame under the threshold warned: %q", buf.String())
	}
}
