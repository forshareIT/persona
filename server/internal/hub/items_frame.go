package hub

import (
	"encoding/json"

	"github.com/nwverse/persona/server/internal/hub/sessioncache"
	"github.com/nwverse/persona/server/internal/proto"
)

const (
	wsItemsFrameBudgetBytes     = sessioncache.WSItemsFrameBudgetBytes
	wsRewriteBroadcastMaxBytes  = sessioncache.WSRewriteBroadcastMaxBytes
	wsRewriteBroadcastMaxFrames = sessioncache.WSRewriteBroadcastMaxFrames

	// wsLargeFrameWarnBytes logs a structured warning (metadata only, never body)
	// whenever an outbound WebSocket frame written by writeWS reaches this size.
	wsLargeFrameWarnBytes = 512 << 10
)

type itemsFrameOpts struct {
	machineID string
	sessionID string
	items     []proto.Item
	span      itemSpan
	backlog   bool
	partial   bool
	fallback  bool
	stale     bool
	moreAfter bool
	batchMore bool
	hasMore   *bool
}

func (o itemsFrameOpts) cacheOpts() sessioncache.ItemsFrameOpts {
	span := sessioncache.NewSpan(o.span.History, o.span.FromSeq, o.span.ToSeq, o.span.ClearFloorSeq)
	return sessioncache.NewItemsFrameOpts(o.machineID, o.sessionID, o.items, span, o.span.CommittedToSeq).
		WithDelivery(o.backlog, o.partial, o.fallback, o.stale).
		WithPaging(o.hasMore, o.moreAfter, o.batchMore)
}

func marshalItemsFrames(opts itemsFrameOpts) ([][]byte, error) {
	return sessioncache.MarshalItemsFrames(opts.cacheOpts())
}

func marshalItemsFramesWithLimits(opts itemsFrameOpts, budget, maxRewriteBytes, maxRewriteFrames int) ([][]byte, bool, error) {
	return sessioncache.MarshalItemsFramesWithLimits(opts.cacheOpts(), budget, maxRewriteBytes, maxRewriteFrames)
}

func (c *client) warnOversizedFrame(b []byte) {
	c.warnOversizedFrameAt(b, wsLargeFrameWarnBytes)
}

func (c *client) warnOversizedFrameAt(b []byte, threshold int) {
	if threshold <= 0 || len(b) < threshold || c.hub == nil || c.hub.logger == nil {
		return
	}
	var meta struct {
		Type      string            `json:"type"`
		MachineID string            `json:"machine_id"`
		SessionID string            `json:"session_id"`
		Sessions  []json.RawMessage `json:"sessions"`
	}
	_ = json.Unmarshal(b, &meta)
	if meta.Type != "sessions" {
		c.hub.logf("warn: oversized websocket frame type=%q machine_id=%q session_id=%q bytes=%d", meta.Type, meta.MachineID, meta.SessionID, len(b))
		return
	}
	// A whole list is big for its row count or for a few big rows: say which, with the biggest row's session.
	rows, biggest, biggestID := oversizedListRows(meta.Sessions)
	c.hub.logf("warn: oversized websocket frame type=%q machine_id=%q session_id=%q bytes=%d rows=%d largest_row_bytes=%d largest_row_session_id=%q",
		meta.Type, meta.MachineID, meta.SessionID, len(b), rows, biggest, biggestID)
}

// oversizedListRows is how many rows a whole session list has, its biggest row's size and that row's session.
func oversizedListRows(rows []json.RawMessage) (int, int, string) {
	biggest := -1
	for i, row := range rows {
		if biggest < 0 || len(row) > len(rows[biggest]) {
			biggest = i
		}
	}
	if biggest < 0 {
		return 0, 0, ""
	}
	var id struct {
		SessionID string `json:"session_id"`
	}
	_ = json.Unmarshal(rows[biggest], &id)
	return len(rows), len(rows[biggest]), id.SessionID
}
