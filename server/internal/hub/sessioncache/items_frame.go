package sessioncache

import (
	"bytes"
	"encoding/json"

	"github.com/nwverse/persona/server/internal/proto"
)

const (
	// WSItemsFrameBudgetBytes caps the serialized JSON size of a single outbound
	// type="items" WebSocket frame. Oversized batches are split into consecutive
	// contiguous frames so clients do not parse multi-megabyte JSON payloads on
	// their UI thread. A single item larger than the budget is still emitted in
	// its own one-item frame so delivery always makes progress.
	WSItemsFrameBudgetBytes = 512 << 10

	// WSRewriteBroadcastMaxBytes and WSRewriteBroadcastMaxFrames cap non-backlog
	// from_seq=0 rewrite broadcasts carrying a history token. An older or
	// un-upgraded node that replays an entire multi-megabyte transcript on a
	// history change would otherwise queue dozens of 512 KiB frames in each
	// subscriber's FIFO outbound channel and delay subsequent sessions updates
	// (such as status: done). Exceeding either cap downgrades the broadcast to a
	// single lightweight history-reset frame (items: [], from_seq: to_seq,
	// to_seq: to_seq) so clients reload only the folded latest window on demand.
	WSRewriteBroadcastMaxBytes  = 2 << 20
	WSRewriteBroadcastMaxFrames = 4
)

// ItemsFrameOpts describes one outbound WebSocket type="items" frame batch before size splitting.
type ItemsFrameOpts struct {
	machineID      string
	sessionID      string
	items          []proto.Item
	span           Span
	committedToSeq *int
	backlog        bool
	partial        bool
	fallback       bool
	stale          bool
	moreAfter      bool
	batchMore      bool
	hasMore        *bool
}

// NewItemsFrameOpts constructs outbound WebSocket items frame options for one batch.
func NewItemsFrameOpts(machineID, sessionID string, items []proto.Item, span Span, committedToSeq *int) ItemsFrameOpts {
	return ItemsFrameOpts{
		machineID:      machineID,
		sessionID:      sessionID,
		items:          items,
		span:           span,
		committedToSeq: committedToSeq,
	}
}

// WithDelivery sets delivery metadata flags on the outbound frame options.
func (o ItemsFrameOpts) WithDelivery(backlog, partial, fallback, stale bool) ItemsFrameOpts {
	o.backlog = backlog
	o.partial = partial
	o.fallback = fallback
	o.stale = stale
	return o
}

// WithPaging sets pagination and multi-frame continuation flags on the outbound frame options.
func (o ItemsFrameOpts) WithPaging(hasMore *bool, moreAfter, batchMore bool) ItemsFrameOpts {
	o.hasMore = hasMore
	o.moreAfter = moreAfter
	o.batchMore = batchMore
	return o
}

// MarshalItemsJSON encodes transcript item payloads without HTML escaping so responses stay compact.
func MarshalItemsJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

func buildItemsFrameMap(opts ItemsFrameOpts, items []proto.Item, span Span, committedToSeq *int, includeHasMore, includeMoreAfter, includeBatchMore bool) map[string]any {
	if items == nil {
		items = []proto.Item{}
	}
	out := map[string]any{
		"type": "items", "machine_id": opts.machineID, "session_id": opts.sessionID, "items": items,
	}
	if span.history != "" {
		out["history"] = span.history
	}
	if span.fromSeq != nil {
		out["from_seq"] = *span.fromSeq
	}
	if span.toSeq != nil {
		out["to_seq"] = *span.toSeq
	}
	if span.clearFloorSeq != nil {
		out["clear_floor_seq"] = *span.clearFloorSeq
	}
	if committedToSeq != nil {
		out["committed_to_seq"] = *committedToSeq
	}
	if opts.backlog {
		out["backlog"] = true
	}
	if opts.partial {
		out["partial"] = true
	}
	if opts.fallback {
		out["fallback"] = true
	}
	if opts.stale {
		out["stale"] = true
	}
	if includeHasMore && opts.hasMore != nil {
		out["has_more"] = *opts.hasMore
	}
	if includeMoreAfter && opts.moreAfter {
		out["more_after"] = true
	}
	if includeBatchMore {
		out["batch_more"] = true
	}
	return out
}

func splitChunkSpan(orig Span, chunk []proto.Item, first, last bool, prevTo int) Span {
	sp := Span{history: orig.history, clearFloorSeq: orig.clearFloorSeq}
	if first {
		sp.fromSeq = orig.fromSeq
	} else if orig.toSeq != nil {
		from := prevTo
		sp.fromSeq = &from
	}
	if orig.toSeq == nil {
		return sp
	}
	if last {
		sp.toSeq = orig.toSeq
		return sp
	}
	chunkTo := prevTo
	if first && orig.fromSeq != nil && *orig.fromSeq > chunkTo {
		chunkTo = *orig.fromSeq
	}
	for _, it := range chunk {
		if it.Seq > chunkTo {
			chunkTo = it.Seq
		}
	}
	if chunkTo > *orig.toSeq {
		chunkTo = *orig.toSeq
	}
	sp.toSeq = &chunkTo
	return sp
}

func canDowngradeRewriteBroadcast(opts ItemsFrameOpts, items []proto.Item) (int, bool) {
	if opts.backlog || opts.span.history == "" || opts.span.fromSeq == nil || *opts.span.fromSeq != 0 || len(items) == 0 {
		return 0, false
	}
	resetSeq := 0
	if opts.span.toSeq != nil && *opts.span.toSeq > resetSeq {
		resetSeq = *opts.span.toSeq
	}
	for _, it := range items {
		if it.Seq > resetSeq {
			resetSeq = it.Seq
		}
	}
	if resetSeq <= 0 {
		return 0, false
	}
	return resetSeq, true
}

func marshalRewriteResetFrame(opts ItemsFrameOpts, resetSeq int) ([][]byte, error) {
	span := Span{
		history:       opts.span.history,
		clearFloorSeq: opts.span.clearFloorSeq,
		fromSeq:       &resetSeq,
		toSeq:         &resetSeq,
	}
	resetOpts := ItemsFrameOpts{
		machineID: opts.machineID,
		sessionID: opts.sessionID,
		span:      span,
	}
	frame, err := MarshalItemsJSON(buildItemsFrameMap(resetOpts, []proto.Item{}, span, nil, false, false, false))
	if err != nil {
		return nil, err
	}
	return [][]byte{frame}, nil
}

// MarshalItemsFrames encodes opts into one or more WebSocket frames using the default budget and rewrite caps.
func MarshalItemsFrames(opts ItemsFrameOpts) ([][]byte, error) {
	frames, _, err := MarshalItemsFramesWithLimits(opts, WSItemsFrameBudgetBytes, WSRewriteBroadcastMaxBytes, WSRewriteBroadcastMaxFrames)
	return frames, err
}

// MarshalItemsFramesWithBudget encodes opts into one or more WebSocket frames using a custom frame byte budget.
func MarshalItemsFramesWithBudget(opts ItemsFrameOpts, budget int) ([][]byte, error) {
	frames, _, err := MarshalItemsFramesWithLimits(opts, budget, WSRewriteBroadcastMaxBytes, WSRewriteBroadcastMaxFrames)
	return frames, err
}

// MarshalItemsFramesWithLimits encodes opts into budget-bounded WebSocket frames, preserving committed_to_seq and
// batch_more across splits, keeping multi-block lines on seq boundaries when possible, and downgrading oversized
// non-backlog rewrite broadcasts to a lightweight history-reset frame.
func MarshalItemsFramesWithLimits(opts ItemsFrameOpts, budget, maxRewriteBytes, maxRewriteFrames int) ([][]byte, bool, error) {
	items := opts.items
	if items == nil {
		items = []proto.Item{}
	}
	full, err := MarshalItemsJSON(buildItemsFrameMap(opts, items, opts.span, opts.committedToSeq, true, true, opts.batchMore))
	if err != nil {
		return nil, false, err
	}
	resetSeq, canDowngrade := canDowngradeRewriteBroadcast(opts, items)
	if canDowngrade && maxRewriteBytes > 0 && len(full) > maxRewriteBytes {
		frames, err := marshalRewriteResetFrame(opts, resetSeq)
		return frames, err == nil, err
	}
	if budget <= 0 || len(full) <= budget || len(items) <= 1 {
		return [][]byte{full}, false, nil
	}

	itemSizes := make([]int, len(items))
	for i := range items {
		b, err := MarshalItemsJSON(items[i])
		if err != nil {
			return nil, false, err
		}
		itemSizes[i] = len(b)
	}

	sampleSpan := opts.span
	if sampleSpan.toSeq != nil && sampleSpan.fromSeq == nil {
		zero := 0
		sampleSpan.fromSeq = &zero
	}
	baseFrame, err := MarshalItemsJSON(buildItemsFrameMap(opts, []proto.Item{}, sampleSpan, opts.committedToSeq, true, true, true))
	if err != nil {
		return nil, false, err
	}
	// Reserve 64 bytes of slack for multi-digit from_seq/to_seq values.
	baseBytes := len(baseFrame) + 64

	// Avoid splitting blocks of the same seq across adjacent frames whenever the preceding items form a non-empty
	// chunk; only split inside a seq when that single seq alone exceeds the frame budget.
	backOffToSeqBoundary := func(start, end int) int {
		if end >= len(items) || end <= start+1 || items[end-1].Seq != items[end].Seq {
			return end
		}
		boundary := end - 1
		for boundary > start && items[boundary-1].Seq == items[end].Seq {
			boundary--
		}
		if boundary > start {
			return boundary
		}
		return end
	}

	var frames [][]byte
	var prevTo int
	for start := 0; start < len(items); {
		first := start == 0
		end := start + 1
		est := baseBytes + itemSizes[start]
		for end < len(items) && est+1+itemSizes[end] <= budget {
			est += 1 + itemSizes[end]
			end++
		}
		end = backOffToSeqBoundary(start, end)
		for {
			last := end == len(items)
			chunk := items[start:end]
			chunkSpan := splitChunkSpan(opts.span, chunk, first, last, prevTo)
			frame, err := MarshalItemsJSON(buildItemsFrameMap(opts, chunk, chunkSpan, opts.committedToSeq, first, last, !last || opts.batchMore))
			if err != nil {
				return nil, false, err
			}
			if len(frame) <= budget || end-start == 1 {
				if chunkSpan.toSeq != nil {
					prevTo = *chunkSpan.toSeq
				}
				frames = append(frames, frame)
				start = end
				break
			}
			end = backOffToSeqBoundary(start, end-1)
		}
	}
	if canDowngrade && maxRewriteFrames > 0 && len(frames) > maxRewriteFrames {
		resetFrames, err := marshalRewriteResetFrame(opts, resetSeq)
		return resetFrames, err == nil, err
	}
	return frames, false, nil
}
