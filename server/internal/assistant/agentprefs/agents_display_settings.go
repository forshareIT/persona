package agentprefs

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/nwverse/persona/server/internal/apierr"
	"github.com/nwverse/persona/server/internal/assistant/agentlistview/agentlistviewadapt"
	"github.com/nwverse/persona/server/internal/assistant/botmuxowner"
	"github.com/nwverse/persona/server/internal/assistant/fleetinventory"
	"github.com/nwverse/persona/server/internal/assistant/platform"
	"github.com/nwverse/persona/server/internal/assistant/reqbody"
	"github.com/nwverse/persona/server/internal/assistant/requestrole"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

// The default manager keeps the paired hub's display preference, like navigation and
// triage. This never changes the devices' per-machine inventory or seeBotmux.
const agentsShowBotmuxKey = "agents.show_botmux"
const agentsUseHerdrTabNameKey = "agents.use_herdr_tab_name"
const agentsSortByActivityKey = "agents.sort_by_activity"
const agentsShowFilterKey = "agents.show_filter"

// Opt-in retention for read Unread / Just finished rows across Web page navigations (#19618): off by default.
const agentsKeepSeenUnreadKey = "agents.keep_seen_unread"

// The Agents list's grouping and sort (#18750): one choice every client follows, the words agentlistviewadapt knows.
const agentsGroupingKey = "agents.grouping"
const agentsSortKey = "agents.sort"

// The Agents list's row style (#18851), the same words as the iPhone's.
const agentsRowStyleKey = "agents.row_style"

// Quiet mode for Agent-introduced sessions in Unread (#19545): off by default until the user opts in.
const agentsHideAgentIntroducedUnreadKey = "agents.hide_agent_introduced_unread"

// Separate list-only Unread quiet preferences. Turning them off restores previous behavior without changing read marks.
const agentsHideBackgroundUnreadKey = "agents.hide_background_unread"
const agentsHideRoutineTaskUnreadKey = "agents.hide_routine_task_unread"
const agentsUnreadQuietOriginsKey = "agents.unread_quiet_origins"
const agentsUnreadQuietPrefixesKey = "agents.unread_quiet_prefixes"
const agentsUnreadSettleHoursKey = "agents.unread_settle_hours"

// LoadBackgroundUnread warms local Unread rules, promotions and delivery receipts before the first fleet publication.
// A secondary manager's own store must not displace the shared choice on reconnect.
func (c *Component) LoadBackgroundUnread(ctx context.Context) {
	if st := c.host.Store(); st != nil {
		c.backgroundMu.Lock()
		pol := readQuietPolicyBestEffort(ctx, st)
		c.localPolicy.Store(&pol)
		var keepSeen bool
		if _, err := st.Setting(ctx, agentsKeepSeenUnreadKey, &keepSeen); err == nil {
			c.localKeepSeen.Store(keepSeen)
			c.keepSeenLoaded.Store(true)
		}
		c.backgroundMu.Unlock()
	}
	c.LoadPromoted(ctx)
	c.deliveryMu.Lock()
	defer c.deliveryMu.Unlock()
	_ = c.loadDeliveriesLocked(ctx) // Missing evidence leaves rows visible. Retry on reconnect or a receipt.
}

// KeepSeenUnread reports the effective opt-in setting that keeps read rows in Unread across navigations.
func (c *Component) KeepSeenUnread() bool {
	if s := c.sharedKeepSeen.Load(); s != 0 {
		return s == 2
	}
	return c.localKeepSeen.Load()
}

// BroadHideAgentIntroducedUnread reports the lock-free cached broad hide_agent_introduced_unread toggle.
func (c *Component) BroadHideAgentIntroducedUnread() bool {
	return c.hideAgentIntro.Load()&3 == 2
}

func readQuietPolicy(ctx context.Context, st interface {
	Setting(context.Context, string, any) (bool, error)
}) (fleetinventory.UnreadQuietPolicy, error) {
	var pol fleetinventory.UnreadQuietPolicy
	var on bool
	if _, err := st.Setting(ctx, agentsHideBackgroundUnreadKey, &on); err != nil {
		return pol, err
	}
	pol.HideBackgroundUnread = on
	on = false
	if _, err := st.Setting(ctx, agentsHideRoutineTaskUnreadKey, &on); err != nil {
		return pol, err
	}
	pol.HideRoutineTaskUnread = on
	var origins []string
	if _, err := st.Setting(ctx, agentsUnreadQuietOriginsKey, &origins); err != nil {
		return pol, err
	}
	if valid, verr := fleetinventory.ValidateUnreadQuietOrigins(origins); verr == nil {
		pol.QuietOrigins = valid
	}
	var prefixes []string
	if _, err := st.Setting(ctx, agentsUnreadQuietPrefixesKey, &prefixes); err != nil {
		return pol, err
	}
	if valid, verr := fleetinventory.ValidateUnreadQuietPrefixes(prefixes); verr == nil {
		pol.QuietPrefixes = valid
	}
	var settle int
	if _, err := st.Setting(ctx, agentsUnreadSettleHoursKey, &settle); err != nil {
		return pol, err
	}
	if valid, verr := fleetinventory.ValidateUnreadSettleHours(settle); verr == nil {
		pol.SettleHours = valid
	}
	return pol, nil
}

func readQuietPolicyBestEffort(ctx context.Context, st interface {
	Setting(context.Context, string, any) (bool, error)
}) fleetinventory.UnreadQuietPolicy {
	var pol fleetinventory.UnreadQuietPolicy
	var on bool
	if _, err := st.Setting(ctx, agentsHideBackgroundUnreadKey, &on); err == nil {
		pol.HideBackgroundUnread = on
	}
	on = false
	if _, err := st.Setting(ctx, agentsHideRoutineTaskUnreadKey, &on); err == nil {
		pol.HideRoutineTaskUnread = on
	}
	var origins []string
	if _, err := st.Setting(ctx, agentsUnreadQuietOriginsKey, &origins); err == nil {
		if valid, verr := fleetinventory.ValidateUnreadQuietOrigins(origins); verr == nil {
			pol.QuietOrigins = valid
		}
	}
	var prefixes []string
	if _, err := st.Setting(ctx, agentsUnreadQuietPrefixesKey, &prefixes); err == nil {
		if valid, verr := fleetinventory.ValidateUnreadQuietPrefixes(prefixes); verr == nil {
			pol.QuietPrefixes = valid
		}
	}
	var settle int
	if _, err := st.Setting(ctx, agentsUnreadSettleHoursKey, &settle); err == nil {
		if valid, verr := fleetinventory.ValidateUnreadSettleHours(settle); verr == nil {
			pol.SettleHours = valid
		}
	}
	return pol
}

// UnreadQuietPolicy reads no store and never issues an RPC under the list publisher's lock.
func (c *Component) UnreadQuietPolicy() fleetinventory.UnreadQuietPolicy {
	if shared := c.sharedPolicy.Load(); shared != nil {
		return *shared
	}
	if local := c.localPolicy.Load(); local != nil {
		return *local
	}
	return fleetinventory.UnreadQuietPolicy{}
}

// HideBackgroundUnread reads no store and never issues an RPC under the list publisher's lock.
func (c *Component) HideBackgroundUnread() bool {
	return c.UnreadQuietPolicy().HideBackgroundUnread
}

// applySharedSnapshot installs a secondary manager's shared display snapshot (or owner fallback
// when clearShared is true) atomically only when hideAgentIntro's generation still matches cur,
// preventing stale out-of-order RPC replies from overwriting newer shared or local state.
func (c *Component) applySharedSnapshot(cur uint64, pol *fleetinventory.UnreadQuietPolicy, clearShared bool, hideIntro *bool, keepSeen *bool, localKeepSeen *bool) (bool, bool) {
	c.backgroundMu.Lock()
	if c.hideAgentIntro.Load() != cur {
		latest := c.hideAgentIntro.Load()&3 == 2
		c.backgroundMu.Unlock()
		return latest, false
	}
	before := c.UnreadQuietPolicy()
	if pol != nil {
		cp := pol.Clone()
		c.sharedPolicy.Store(&cp)
		if keepSeen != nil {
			if *keepSeen {
				c.sharedKeepSeen.Store(2)
			} else {
				c.sharedKeepSeen.Store(1)
			}
		} else {
			c.sharedKeepSeen.Store(0)
		}
	} else if clearShared {
		c.sharedPolicy.Store(nil)
		c.sharedKeepSeen.Store(0)
	}
	if localKeepSeen != nil {
		c.localKeepSeen.Store(*localKeepSeen)
		c.keepSeenLoaded.Store(true)
	}
	changed := !before.Equal(c.UnreadQuietPolicy())
	result := cur&3 == 2
	if hideIntro != nil {
		result = c.updateHideAgentIntro(cur, false, *hideIntro)
	}
	c.backgroundMu.Unlock()
	if changed {
		c.host.UnreadChanged(true)
	}
	return result, true
}

func (c *Component) saveQuietSetting(ctx context.Context, st platform.Store, key string, val any, apply func(*fleetinventory.UnreadQuietPolicy)) error {
	c.backgroundMu.Lock()
	before := c.UnreadQuietPolicy()
	var next fleetinventory.UnreadQuietPolicy
	if cur := c.localPolicy.Load(); cur != nil {
		next = cur.Clone()
	} else {
		// Cold manager write before LoadBackgroundUnread: require clean sibling hydration so a
		// transient read failure never wipes persisted sibling quiet settings from the live cache.
		hydrated, err := readQuietPolicy(ctx, st)
		if err != nil {
			c.backgroundMu.Unlock()
			return err
		}
		next = hydrated
	}
	err := st.PutSetting(ctx, key, val)
	changed := false
	if err == nil {
		apply(&next)
		c.localPolicy.Store(&next)
		changed = c.sharedPolicy.Load() == nil && !before.Equal(c.UnreadQuietPolicy())
	}
	c.backgroundMu.Unlock()
	if changed {
		c.host.UnreadChanged(true)
	}
	return err
}

// ReadDisplay returns this store's display settings. A shared quiet choice
// remains authoritative on a secondary manager. It fails without a store.
func (c *Component) ReadDisplay(ctx context.Context) (assistantwire.AgentsDisplay, error) {
	agents := c.host.Hello(ctx).Agents
	out := assistantwire.AgentsDisplay{
		ShowBotmux:          true,
		SortByActivity:      agents.SortByActivity != nil && *agents.SortByActivity,
		ShowFilter:          agents.ShowFilter != nil && *agents.ShowFilter,
		UnreadQuietOrigins:  []string{},
		UnreadQuietPrefixes: []string{},
	}
	st := c.host.Store()
	if st == nil {
		return out, errors.New("Agents display settings need a database")
	}
	var err error
	out.Configured, err = st.Setting(ctx, agentsShowBotmuxKey, &out.ShowBotmux)
	if err == nil {
		_, err = st.Setting(ctx, agentsUseHerdrTabNameKey, &out.UseHerdrTabName)
	}
	activitySaved := false
	if err == nil {
		activitySaved, err = st.Setting(ctx, agentsSortByActivityKey, &out.SortByActivity)
	}
	if err == nil {
		_, err = st.Setting(ctx, agentsShowFilterKey, &out.ShowFilter)
	}
	if err == nil {
		_, err = st.Setting(ctx, agentsKeepSeenUnreadKey, &out.KeepSeenUnread)
	}
	if err == nil {
		out.BotmuxOwnerUnionID, err = c.host.BotmuxOwner().Read(ctx)
	}
	if err == nil {
		_, err = st.Setting(ctx, agentsHideAgentIntroducedUnreadKey, &out.HideAgentIntroducedUnread)
	}
	if err == nil {
		_, err = st.Setting(ctx, agentsHideBackgroundUnreadKey, &out.HideBackgroundUnread)
	}
	if err == nil {
		_, err = st.Setting(ctx, agentsHideRoutineTaskUnreadKey, &out.HideRoutineTaskUnread)
	}
	if err == nil {
		var origins []string
		if _, err = st.Setting(ctx, agentsUnreadQuietOriginsKey, &origins); err == nil {
			if valid, verr := fleetinventory.ValidateUnreadQuietOrigins(origins); verr == nil {
				out.UnreadQuietOrigins = valid
			}
		}
	}
	if err == nil {
		var prefixes []string
		if _, err = st.Setting(ctx, agentsUnreadQuietPrefixesKey, &prefixes); err == nil {
			if valid, verr := fleetinventory.ValidateUnreadQuietPrefixes(prefixes); verr == nil {
				out.UnreadQuietPrefixes = valid
			}
		}
	}
	if err == nil {
		var settle int
		if _, err = st.Setting(ctx, agentsUnreadSettleHoursKey, &settle); err == nil {
			if valid, verr := fleetinventory.ValidateUnreadSettleHours(settle); verr == nil {
				out.UnreadSettleHours = valid
			}
		}
	}
	if err == nil {
		c.setLocalDisplayCached(out.HideAgentIntroducedUnread, out.KeepSeenUnread)
		err = readAgentsListView(ctx, st, &out, activitySaved || agents.SortByActivity != nil)
	}
	return out, err
}

// readAgentsListView fills out's Grouping and Sort from what was saved (#18750). A saved word this version does not know
// (written by a newer one) reads as unset. Without a saved sort, a saved or configured sort_by_activity (`activityKnown`)
// stands for one.
func readAgentsListView(ctx context.Context, st interface {
	Setting(context.Context, string, any) (bool, error)
}, out *assistantwire.AgentsDisplay, activityKnown bool) error {
	var grouping assistantwire.AgentsGrouping
	found, err := st.Setting(ctx, agentsGroupingKey, &grouping)
	if err != nil {
		return err
	}
	if found {
		out.Grouping, _ = agentlistviewadapt.Grouping(grouping)
	}
	var sort assistantwire.AgentsSort
	if found, err = st.Setting(ctx, agentsSortKey, &sort); err != nil {
		return err
	}
	if order, bad := agentlistviewadapt.Order(sort); found && bad == nil {
		out.Sort, out.SortByActivity = order.Sort, order.SortByActivity
	} else if activityKnown {
		out.Sort = agentlistviewadapt.OrderOfActivity(out.SortByActivity).Sort
	}
	var style assistantwire.AgentsRowStyle
	if found, err = st.Setting(ctx, agentsRowStyleKey, &style); err != nil {
		return err
	}
	if found {
		out.RowStyle, _ = agentlistviewadapt.RowStyle(style)
	}
	return nil
}

// UseHerdrTabName says whether Agent rows take the herdr tab's name: the default manager's choice while the assistant
// runs a fleet and the hub answers within 2 s, else the one in this manager's store; off when neither has one.
func (c *Component) UseHerdrTabName(ctx context.Context) bool {
	if c.host.FleetOn() {
		// An Agent's manager may differ from the one that stores this hub-wide choice.
		var shared struct {
			UseHerdrTabName *bool `json:"use_herdr_tab_name"`
		}
		readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := c.host.AppCall(readCtx, assistantwire.AppSettings, assistantwire.AgentsDisplayGet, nil, &shared)
		cancel()
		if err == nil && shared.UseHerdrTabName != nil {
			return *shared.UseHerdrTabName
		}
	}
	var on bool
	if st := c.host.Store(); st != nil {
		_, err := st.Setting(ctx, agentsUseHerdrTabNameKey, &on)
		return err == nil && on
	}
	return false
}

// Routes serves Agents display settings, Unread promotion and per-version delivery receipts.
func (c *Component) Routes() {
	c.promoteRoutes()
	c.host.Handle("POST /api/v1/sessions/{mid}/{sid}/unread-delivery", c.unreadDelivery)
	c.host.Handle("GET /api/v1/agents/display-settings", func(w http.ResponseWriter, r *http.Request) {
		out, err := c.ReadDisplay(r.Context())
		if err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, err)
			return
		}
		apierr.WriteJSON(w, out)
	})
	c.host.Handle("PUT /api/v1/agents/display-settings", func(w http.ResponseWriter, r *http.Request) {
		if !requestrole.Full(r) {
			apierr.Write(w, http.StatusForbidden, errors.New("only full access may change Agents display settings"))
			return
		}
		var in struct {
			ShowBotmux                *bool     `json:"show_botmux"`
			UseHerdrTabName           *bool     `json:"use_herdr_tab_name"`
			SortByActivity            *bool     `json:"sort_by_activity"`
			ShowFilter                *bool     `json:"show_filter"`
			KeepSeenUnread            *bool     `json:"keep_seen_unread"`
			HideBackgroundUnread      *bool     `json:"hide_background_unread"`
			HideAgentIntroducedUnread *bool     `json:"hide_agent_introduced_unread"`
			HideRoutineTaskUnread     *bool     `json:"hide_routine_task_unread"`
			UnreadQuietOrigins        *[]string `json:"unread_quiet_origins"`
			UnreadQuietPrefixes       *[]string `json:"unread_quiet_prefixes"`
			UnreadSettleHours         *int      `json:"unread_settle_hours"`
			// BotmuxOwnerUnionID: a union_id (on_…, trimmed) or "" to clear it.
			BotmuxOwnerUnionID *string `json:"botmux_owner_union_id"`
			// Grouping and Sort: one of the words agentlistviewadapt knows (#18750); any other is a 400.
			Grouping    *assistantwire.AgentsGrouping `json:"grouping"`
			Sort        *assistantwire.AgentsSort     `json:"sort"`
			RowStyle    *assistantwire.AgentsRowStyle `json:"row_style"`
			OnlyIfUnset bool                          `json:"only_if_unset"`
		}
		err := reqbody.Decode(w, r, &in, 1<<16)
		sent := 0
		for _, p := range []*bool{
			in.ShowBotmux, in.UseHerdrTabName, in.SortByActivity, in.ShowFilter,
			in.KeepSeenUnread, in.HideAgentIntroducedUnread, in.HideBackgroundUnread, in.HideRoutineTaskUnread,
		} {
			if p != nil {
				sent++
			}
		}
		for _, set := range []bool{
			in.BotmuxOwnerUnionID != nil, in.Grouping != nil, in.Sort != nil, in.RowStyle != nil,
			in.UnreadQuietOrigins != nil, in.UnreadQuietPrefixes != nil, in.UnreadSettleHours != nil,
		} {
			if set {
				sent++
			}
		}
		if err != nil || sent != 1 || in.OnlyIfUnset && in.ShowBotmux == nil {
			reqbody.WriteErr(w, err, errors.New("send one of show_botmux, use_herdr_tab_name, sort_by_activity, show_filter, keep_seen_unread, hide_agent_introduced_unread, hide_background_unread, hide_routine_task_unread, unread_quiet_origins, unread_quiet_prefixes, unread_settle_hours, botmux_owner_union_id, grouping, sort or row_style, with only_if_unset allowed for show_botmux"))
			return
		}
		var grouping assistantwire.AgentsGrouping
		if in.Grouping != nil {
			if grouping, err = agentlistviewadapt.Grouping(*in.Grouping); err != nil {
				apierr.Write(w, http.StatusBadRequest, err)
				return
			}
		}
		var style assistantwire.AgentsRowStyle
		if in.RowStyle != nil {
			if style, err = agentlistviewadapt.RowStyle(*in.RowStyle); err != nil {
				apierr.Write(w, http.StatusBadRequest, err)
				return
			}
		}
		// a sort and the older switch are saved together, the sort first: GET reads a saved sort before the switch
		var order assistantwire.AgentsOrder
		if in.Sort != nil {
			if order, err = agentlistviewadapt.Order(*in.Sort); err != nil {
				apierr.Write(w, http.StatusBadRequest, err)
				return
			}
		} else if in.SortByActivity != nil {
			order = agentlistviewadapt.OrderOfActivity(*in.SortByActivity)
		}
		var owner proto.BotmuxOwnerUnionID
		if in.BotmuxOwnerUnionID != nil {
			var ok bool
			if owner, ok = proto.ParseBotmuxOwnerUnionID(*in.BotmuxOwnerUnionID); !ok {
				apierr.Write(w, http.StatusBadRequest, botmuxowner.ErrUnionID)
				return
			}
		}
		var quietOrigins []string
		if in.UnreadQuietOrigins != nil {
			if quietOrigins, err = fleetinventory.ValidateUnreadQuietOrigins(*in.UnreadQuietOrigins); err != nil {
				apierr.Write(w, http.StatusBadRequest, err)
				return
			}
		}
		var quietPrefixes []string
		if in.UnreadQuietPrefixes != nil {
			if quietPrefixes, err = fleetinventory.ValidateUnreadQuietPrefixes(*in.UnreadQuietPrefixes); err != nil {
				apierr.Write(w, http.StatusBadRequest, err)
				return
			}
		}
		var settleHours int
		if in.UnreadSettleHours != nil {
			if settleHours, err = fleetinventory.ValidateUnreadSettleHours(*in.UnreadSettleHours); err != nil {
				apierr.Write(w, http.StatusBadRequest, err)
				return
			}
		}
		st := c.host.Store()
		if st == nil {
			apierr.Write(w, http.StatusServiceUnavailable, errors.New("Agents display settings need a database"))
			return
		}
		switch {
		case in.OnlyIfUnset:
			ifUnset, ok := st.(interface {
				PutSettingIfUnset(context.Context, string, any) error
			})
			if !ok {
				apierr.Write(w, http.StatusServiceUnavailable, errors.New("atomic settings migration unavailable"))
				return
			}
			err = ifUnset.PutSettingIfUnset(r.Context(), agentsShowBotmuxKey, *in.ShowBotmux)
		case in.ShowBotmux != nil:
			err = st.PutSetting(r.Context(), agentsShowBotmuxKey, *in.ShowBotmux)
		case in.UseHerdrTabName != nil:
			err = st.PutSetting(r.Context(), agentsUseHerdrTabNameKey, *in.UseHerdrTabName)
		case in.SortByActivity != nil || in.Sort != nil:
			if err = st.PutSetting(r.Context(), agentsSortKey, order.Sort); err == nil {
				err = st.PutSetting(r.Context(), agentsSortByActivityKey, order.SortByActivity)
			}
		case in.Grouping != nil:
			err = st.PutSetting(r.Context(), agentsGroupingKey, grouping)
		case in.RowStyle != nil:
			err = st.PutSetting(r.Context(), agentsRowStyleKey, style)
		case in.BotmuxOwnerUnionID != nil:
			err = c.host.BotmuxOwner().Save(r.Context(), owner)
		case in.KeepSeenUnread != nil:
			err = st.PutSetting(r.Context(), agentsKeepSeenUnreadKey, *in.KeepSeenUnread)
			if err == nil {
				c.setKeepSeenUnreadCached(*in.KeepSeenUnread)
			}
		case in.HideBackgroundUnread != nil:
			on := *in.HideBackgroundUnread
			err = c.saveQuietSetting(r.Context(), st, agentsHideBackgroundUnreadKey, on, func(p *fleetinventory.UnreadQuietPolicy) { p.HideBackgroundUnread = on })
		case in.HideRoutineTaskUnread != nil:
			on := *in.HideRoutineTaskUnread
			err = c.saveQuietSetting(r.Context(), st, agentsHideRoutineTaskUnreadKey, on, func(p *fleetinventory.UnreadQuietPolicy) { p.HideRoutineTaskUnread = on })
		case in.UnreadQuietOrigins != nil:
			err = c.saveQuietSetting(r.Context(), st, agentsUnreadQuietOriginsKey, quietOrigins, func(p *fleetinventory.UnreadQuietPolicy) { p.QuietOrigins = quietOrigins })
		case in.UnreadQuietPrefixes != nil:
			err = c.saveQuietSetting(r.Context(), st, agentsUnreadQuietPrefixesKey, quietPrefixes, func(p *fleetinventory.UnreadQuietPolicy) { p.QuietPrefixes = quietPrefixes })
		case in.UnreadSettleHours != nil:
			err = c.saveQuietSetting(r.Context(), st, agentsUnreadSettleHoursKey, settleHours, func(p *fleetinventory.UnreadQuietPolicy) { p.SettleHours = settleHours })
		case in.HideAgentIntroducedUnread != nil:
			err = st.PutSetting(r.Context(), agentsHideAgentIntroducedUnreadKey, *in.HideAgentIntroducedUnread)
		default:
			err = st.PutSetting(r.Context(), agentsShowFilterKey, *in.ShowFilter)
		}
		if err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, err)
			return
		}
		if in.BotmuxOwnerUnionID != nil {
			c.host.BotmuxOwner().SyncToNodes(r.Context())
		}
		if in.HideAgentIntroducedUnread != nil {
			c.setHideAgentIntroducedUnreadCached(*in.HideAgentIntroducedUnread)
			c.host.UnreadChanged(false)
		}
		out, err := c.ReadDisplay(r.Context())
		if err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, err)
			return
		}
		apierr.WriteJSON(w, out)
	})
}

const hideAgentIntroSharedTTL = 30 * time.Second

func (c *Component) updateHideAgentIntro(cur uint64, force, on bool) bool {
	code := uint64(1)
	if on {
		code = 2
	}
	for {
		if force {
			cur = c.hideAgentIntro.Load()
		}
		if c.hideAgentIntro.CompareAndSwap(cur, ((cur>>2)+1)<<2|code) {
			// A local display read is not a refresh from the default manager.
			if !force {
				c.hideAgentIntroAt.Store(time.Now().UnixNano())
			}
			return on
		}
		if !force {
			return on
		}
	}
}

// A local read (including Highlights) can update the owner's cache. A
// secondary manager already using the shared display settings must keep
// the hub value paired with its refresh time, even if its store differs.
func (c *Component) setHideAgentIntroducedUnreadCached(on bool) {
	c.backgroundMu.Lock()
	defer c.backgroundMu.Unlock()
	if c.sharedPolicy.Load() == nil {
		c.updateHideAgentIntro(0, true, on)
	}
}

func (c *Component) setLocalDisplayCached(hideIntro, keepSeen bool) {
	c.backgroundMu.Lock()
	defer c.backgroundMu.Unlock()
	c.localKeepSeen.Store(keepSeen)
	c.keepSeenLoaded.Store(true)
	if c.sharedPolicy.Load() == nil {
		c.updateHideAgentIntro(0, true, hideIntro)
	}
}

func (c *Component) setKeepSeenUnreadCached(on bool) {
	c.backgroundMu.Lock()
	defer c.backgroundMu.Unlock()
	c.localKeepSeen.Store(on)
	c.keepSeenLoaded.Store(true)
}

// HideAgentIntroducedUnread reports whether quiet mode for Agent-introduced Unread is enabled (#19545).
func (c *Component) HideAgentIntroducedUnread(ctx context.Context) bool {
	cur := c.hideAgentIntro.Load()
	if state := cur & 3; state != 0 && (!c.host.FleetOn() || time.Since(time.Unix(0, c.hideAgentIntroAt.Load())) < hideAgentIntroSharedTTL) {
		return state == 2
	}
	clearShared := false
	if c.host.FleetOn() {
		var shared struct {
			KeepSeenUnread            *bool    `json:"keep_seen_unread"`
			HideBackgroundUnread      bool     `json:"hide_background_unread"`
			HideAgentIntroducedUnread *bool    `json:"hide_agent_introduced_unread"`
			HideRoutineTaskUnread     bool     `json:"hide_routine_task_unread"`
			UnreadQuietOrigins        []string `json:"unread_quiet_origins"`
			UnreadQuietPrefixes       []string `json:"unread_quiet_prefixes"`
			UnreadSettleHours         int      `json:"unread_settle_hours"`
		}
		readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := c.host.AppCall(readCtx, assistantwire.AppSettings, assistantwire.AgentsDisplayGet, nil, &shared)
		cancel()
		if err == nil {
			if shared.HideAgentIntroducedUnread != nil {
				pol := fleetinventory.UnreadQuietPolicy{
					HideBackgroundUnread:  shared.HideBackgroundUnread,
					HideRoutineTaskUnread: shared.HideRoutineTaskUnread,
				}
				if valid, verr := fleetinventory.ValidateUnreadQuietOrigins(shared.UnreadQuietOrigins); verr == nil {
					pol.QuietOrigins = valid
				}
				if valid, verr := fleetinventory.ValidateUnreadQuietPrefixes(shared.UnreadQuietPrefixes); verr == nil {
					pol.QuietPrefixes = valid
				}
				if valid, verr := fleetinventory.ValidateUnreadSettleHours(shared.UnreadSettleHours); verr == nil {
					pol.SettleHours = valid
				}
				on, _ := c.applySharedSnapshot(cur, &pol, false, shared.HideAgentIntroducedUnread, shared.KeepSeenUnread, nil)
				return on
			}
			clearShared = true
		}
	}
	var localHide *bool
	var localKeep *bool
	if st := c.host.Store(); st != nil {
		var on bool
		if _, err := st.Setting(ctx, agentsHideAgentIntroducedUnreadKey, &on); err == nil {
			localHide = &on
		}
		var keep bool
		if _, err := st.Setting(ctx, agentsKeepSeenUnreadKey, &keep); err == nil {
			localKeep = &keep
		}
	}
	if clearShared || localHide != nil || localKeep != nil {
		on, _ := c.applySharedSnapshot(cur, nil, clearShared, localHide, nil, localKeep)
		return on
	}
	return cur&3 == 2
}
