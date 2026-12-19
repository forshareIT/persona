package agentprefs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"time"

	"github.com/nwverse/persona/server/internal/apierr"
	"github.com/nwverse/persona/server/internal/assistant/requestrole"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

const agentsUnreadDeliveriesKey = "agents.unread_deliveries"
const maxUnreadDeliveries = 2048

// The caller verifies delivery. Keep only the version it observed, never a provider
// identifier, message, or read mark. A revision alone can repeat after a rewind.
type deliveryVersion struct {
	Rev       int64     `json:"rev"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (v deliveryVersion) matches(rev int64, at time.Time) bool {
	return rev > 0 && !at.IsZero() && v.Rev == rev && v.UpdatedAt.Equal(at)
}

// Indexed by the same canonical machine/session pair as promotions. Stored separately
// so a receipt can never displace a promotion, including during a rolling upgrade.
type deliveryVersions map[string]deliveryVersion

func (c *Component) deliveryMatcher(machine string) func(string, int64, time.Time) bool {
	snap := c.deliveries.Load()
	if snap == nil || len(*snap) == 0 {
		return nil
	}
	return func(sid string, rev int64, at time.Time) bool {
		return (*snap)[unreadPromoteKey(machine, sid)].matches(rev, at)
	}
}

func (c *Component) loadDeliveriesLocked(ctx context.Context) error {
	if c.deliveries.Load() != nil {
		return nil
	}
	st := c.host.Store()
	if st == nil {
		return errors.New("delivery store unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, promotedStoreTimeout)
	defer cancel()
	var m deliveryVersions
	if _, err := st.Setting(ctx, agentsUnreadDeliveriesKey, &m); err != nil {
		return err
	}
	if m == nil {
		m = make(deliveryVersions)
	}
	c.deliveries.Store(&m)
	return nil
}

func (c *Component) unreadDelivery(w http.ResponseWriter, r *http.Request) {
	if !requestrole.Full(r) || r.Header.Get(assistantwire.ExtensionHeader) != "" {
		apierr.Write(w, http.StatusForbidden, requestrole.ErrAnswerOnly)
		return
	}
	mid, sid := r.PathValue("mid"), r.PathValue("sid")
	if mid == "" || sid == "" || assistantwire.ValidateSubagentStartField(mid, 128, "machine_id") != nil || assistantwire.ValidateSubagentStartField(sid, 256, "session_id") != nil {
		apierr.Write(w, http.StatusBadRequest, errors.New("invalid machine_id or session_id"))
		return
	}
	mid = c.canonMachine(mid)
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4097))
	if err != nil {
		apierr.Write(w, http.StatusBadRequest, err)
		return
	}
	if len(raw) > 4096 {
		apierr.Write(w, http.StatusRequestEntityTooLarge, errors.New("request body is too large"))
		return
	}
	var in struct {
		deliveryVersion
		Delivered *bool `json:"delivered"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(&struct{}{}) != io.EOF || in.Delivered == nil || in.Rev <= 0 || in.UpdatedAt.IsZero() {
		apierr.Write(w, http.StatusBadRequest, errors.New("delivered, a positive rev and updated_at are required"))
		return
	}
	changed, status, err := c.setDelivery(r.Context(), mid, sid, in.deliveryVersion, *in.Delivered)
	if err != nil {
		apierr.Write(w, status, err)
		return
	}
	if changed {
		c.host.UnreadChanged(true)
	}
	apierr.WriteJSON(w, struct {
		OK        bool   `json:"ok"`
		MachineID string `json:"machine_id"`
		SessionID string `json:"session_id"`
		deliveryVersion
		Delivered bool `json:"delivered"`
		Changed   bool `json:"changed"`
	}{true, mid, sid, in.deliveryVersion, *in.Delivered, changed})
}

// Serialize live validation and replacement. List publication only reads the
// immutable snapshot, and checks the exact version again on every projection.
func (c *Component) setDelivery(ctx context.Context, mid, sid string, v deliveryVersion, delivered bool) (bool, int, error) {
	c.deliveryMu.Lock()
	defer c.deliveryMu.Unlock()
	stale := errors.New("delivery does not match the current result")
	if delivered {
		row, ok := c.liveActiveSession(ctx, mid, sid)
		if !ok {
			return false, http.StatusNotFound, errors.New("session is not available")
		}
		if row.Status != proto.StatusDone || row.State != proto.StateUnread || !v.matches(row.Rev, row.UpdatedAt) {
			return false, http.StatusConflict, stale
		}
	}
	st := c.host.Store()
	if st == nil || c.loadDeliveriesLocked(ctx) != nil {
		return false, http.StatusServiceUnavailable, errors.New("delivery store unavailable")
	}
	key := unreadPromoteKey(mid, sid)
	cur := *c.deliveries.Load()
	prev, exists := cur[key]
	same := prev.matches(v.Rev, v.UpdatedAt)
	// A delayed withdrawal may remove its own stale entry even after the row
	// advances, but must never clear a receipt for a different turn.
	if !delivered && exists && !same {
		return false, http.StatusConflict, stale
	}
	if delivered && same || !delivered && !exists {
		return false, http.StatusOK, nil
	}
	next := maps.Clone(cur)
	if delivered {
		if !exists && len(next) >= maxUnreadDeliveries {
			var oldest string
			for k, item := range next {
				if oldest == "" || item.UpdatedAt.Before(next[oldest].UpdatedAt) {
					oldest = k
				}
			}
			delete(next, oldest)
		}
		next[key] = v
	} else {
		delete(next, key)
	}
	ctx, cancel := context.WithTimeout(ctx, promotedStoreTimeout)
	defer cancel()
	if err := st.PutSetting(ctx, agentsUnreadDeliveriesKey, next); err != nil {
		return false, http.StatusServiceUnavailable, err
	}
	c.deliveries.Store(&next)
	return true, http.StatusOK, nil
}
