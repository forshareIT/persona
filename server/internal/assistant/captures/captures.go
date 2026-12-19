package captures

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/nwverse/persona/server/internal/apierr"
	"github.com/nwverse/persona/server/internal/assistant/infotag"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/captureswire"
	"github.com/nwverse/persona/server/internal/lazyre"
)

// Quick capture (#13502, docs/assistant/health.md "Quick capture"): what the user jots down from the share sheet, the
// watch, Siri or the web goes into a list of its own. Taking one in is a single write, answered at once: no
// conversation gets a message or a turn. The work loop (capture_sort.go) sorts it into a track and tags it later, in
// one model call, and files the ones it is sure of into that track's inbox/.

// The component depends only on the neutral captureswire planes: captureswire.Reader for the list projection and the
// briefing lines, captureswire.Writer for taking a capture in and the sort/file loop, and captureswire.Store for both.
// The composition-root store (internal/assistant/repositorystore) adapts the database to these signatures through
// db.CapturesWireStore; test fakes implement the same port. This keeps the component free of internal/db ahead of the
// module move in PR-C3.

// Limits of what one capture holds.
const (
	captureTextMax = 32 << 10
	captureURLMax  = 2048
	captureBodyMax = 64 << 10
	captureListMax = 200
)

// captureClientID is a device's id for one capture: what an offline device sends again with each retry.
var captureClientID = lazyre.New(`^[A-Za-z0-9._:-]{8,128}$`)

var (
	captureSources = []string{assistantwire.CaptureSourceShareIOS, assistantwire.CaptureSourceShareAndroid, assistantwire.CaptureSourceWatch,
		assistantwire.CaptureSourceSiri, assistantwire.CaptureSourceWeb, assistantwire.CaptureSourceFeishu, assistantwire.CaptureSourceShortcut}
	captureKinds    = captureStrings(assistantwire.CaptureKindText, assistantwire.CaptureKindURL, assistantwire.CaptureKindVoice)
	captureStatuses = captureStrings(assistantwire.CaptureNew, assistantwire.CaptureSorted, assistantwire.CaptureFiled,
		assistantwire.CaptureDismissed, assistantwire.CaptureFailed)
)

// captureStrings are enum values as plain strings, for validation messages and store filters.
func captureStrings[T ~string](values ...T) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = string(v)
	}
	return out
}

// Routes registers GET and POST /api/v1/assistant/captures, bound once to s, which holds only its Host and the
// Service's Work.
func (s *Component) Routes() {
	s.host.Handle("GET /api/v1/assistant/captures", s.captureList)
	s.host.Handle("POST /api/v1/assistant/captures", s.captureCreate)
}

// captureTarget is track slug when a capture may be filed into it: a track with a directory of its own here
// (spaceTrack: never the health space, nor an archived one) whose config takes captures.
func (s *Component) captureTarget(ctx context.Context, slug string) (Track, bool) {
	e, ok := s.host.SpaceTrack(ctx, slug)
	if !ok || !e.CaptureTarget() {
		return nil, false
	}
	return e, true
}

// captureTargets are the tracks a capture may be filed into, by slug.
func (s *Component) captureTargets(ctx context.Context) []Track {
	var out []Track
	for _, slug := range s.host.SpaceTracks(ctx) {
		if e, ok := s.captureTarget(ctx, slug); ok {
			out = append(out, e)
		}
	}
	return out
}

// checkCapture checks what POST /api/v1/assistant/captures was given, trimmed.
func (s *Component) checkCapture(ctx context.Context, in *assistantwire.CaptureCreate) error {
	in.Text, in.URL, in.SpaceHint = strings.TrimSpace(in.Text), strings.TrimSpace(in.URL), strings.TrimSpace(in.SpaceHint)
	switch {
	case !captureClientID.MatchString(string(in.ClientID)):
		return errors.New("client_id: 8-128 letters, digits, dots, dashes, underscores or colons, the same on every retry")
	case !slices.Contains(captureSources, in.Source):
		return fmt.Errorf("source: one of %s", strings.Join(captureSources, ", "))
	case !in.Kind.Valid():
		return fmt.Errorf("kind: one of %s (images and files come later)", strings.Join(captureKinds, ", "))
	case len(in.Text) > captureTextMax:
		return fmt.Errorf("text: larger than %d bytes", captureTextMax)
	case in.Text == "" && in.URL == "":
		return errors.New("text or url: a capture holds something")
	case in.Kind == assistantwire.CaptureKindURL && in.URL == "":
		return errors.New("url: a link capture has one")
	}
	if in.URL != "" {
		u, err := url.Parse(in.URL)
		if err != nil || len(in.URL) > captureURLMax || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("url: an http or https address of at most %d bytes", captureURLMax)
		}
	}
	if in.SpaceHint != "" {
		if _, ok := s.captureTarget(ctx, in.SpaceHint); !ok {
			return fmt.Errorf("space_hint: %q is not a track that takes captures", in.SpaceHint)
		}
	}
	return nil
}

func (s *Component) captureCreate(w http.ResponseWriter, r *http.Request) {
	if !s.host.UserOnly(w, r) {
		return
	}
	st, ok := s.host.Store().(captureswire.Writer)
	if !ok {
		apierr.Write(w, http.StatusServiceUnavailable, errors.New("capture store unavailable"))
		return
	}
	var in assistantwire.CaptureCreate
	// Fields this version does not know are ignored, so a newer device's capture still goes in.
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, captureBodyMax)).Decode(&in); err != nil {
		apierr.Write(w, http.StatusBadRequest, err)
		return
	}
	ctx := r.Context()
	if err := s.checkCapture(ctx, &in); err != nil {
		apierr.Write(w, http.StatusBadRequest, err)
		return
	}
	got, created, err := st.InsertCapture(ctx, captureswire.Capture{ID: captureswire.CaptureID("cap_" + randomHex(8)),
		ClientID: captureswire.ClientID(in.ClientID), Source: assistantwire.CaptureSource(in.Source), Kind: in.Kind,
		Text: in.Text, URL: in.URL, SpaceHint: captureswire.SpaceSlug(in.SpaceHint)})
	if err != nil {
		apierr.Write(w, http.StatusInternalServerError, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusAccepted
		s.work.kick()
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(assistantwire.CaptureAccepted{ID: assistantwire.CaptureID(got.ID), Status: got.Status,
		Duplicate: !created})
}

func (s *Component) captureList(w http.ResponseWriter, r *http.Request) {
	if !s.host.UserOnly(w, r) {
		return
	}
	st, ok := s.host.Store().(captureswire.Reader)
	if !ok {
		apierr.Write(w, http.StatusServiceUnavailable, errors.New("capture store unavailable"))
		return
	}
	var f captureswire.Filter
	if status := r.URL.Query().Get("status"); status != "" {
		if !assistantwire.CaptureStatus(status).Valid() {
			apierr.Write(w, http.StatusBadRequest, fmt.Errorf("status: one of %s", strings.Join(captureStatuses, ", ")))
			return
		}
		f.Statuses = []assistantwire.CaptureStatus{assistantwire.CaptureStatus(status)}
	}
	f.Limit = captureListMax
	ctx := r.Context()
	rows, err := st.Captures(ctx, f)
	if err != nil {
		apierr.Write(w, http.StatusInternalServerError, err)
		return
	}
	cats := s.captureCategories(ctx, rows)
	out := assistantwire.Captures{Captures: []assistantwire.Capture{}}
	for _, c := range rows {
		out.Captures = append(out.Captures, wireCapture(c, cats[string(c.ID)]))
	}
	apierr.WriteJSON(w, out)
}

// captureCats are a capture's information categories and whether it was tagged at all.
type captureCats struct {
	cats   []string
	tagged bool
}

// sensitive: outside the capture list it is used as sensitive information: it carries a category, or it was not
// tagged (yet, or the tagging failed).
func (c captureCats) sensitive() bool { return len(c.cats) > 0 || !c.tagged }

// captureCategories are the categories of captures rows, by id (captureCats{} for one never tagged or unreadable).
func (s *Component) captureCategories(ctx context.Context, rows []captureswire.Capture) map[string]captureCats {
	out := map[string]captureCats{}
	st, ok := s.host.Store().(infotag.CategoryStore)
	if !ok || len(rows) == 0 {
		return out
	}
	ids := make([]string, 0, len(rows))
	for _, c := range rows {
		ids = append(ids, string(c.ID))
	}
	rctx, cancel := context.WithTimeout(ctx, infotag.StoreTimeout)
	defer cancel()
	tags, err := st.InfoCategories(rctx, infotag.CategoryCapture, ids)
	if err != nil {
		s.host.Logf("captures: read categories: %v", err)
		return out
	}
	for id, list := range tags {
		var c captureCats
		for _, t := range list {
			c.tagged = true
			if !t.RemovedByUser {
				c.cats = append(c.cats, t.Category)
			}
		}
		c.cats, _ = s.host.NormalCategories(c.cats)
		out[id] = c
	}
	return out
}

// wireCapture is c as the apps see it.
func wireCapture(c captureswire.Capture, cats captureCats) assistantwire.Capture {
	out := assistantwire.Capture{ID: assistantwire.CaptureID(c.ID), ClientID: assistantwire.CaptureClientID(c.ClientID), CreatedAt: c.CreatedAt,
		Source: string(c.Source), Kind: c.Kind, Text: c.Text, URL: c.URL, SpaceHint: string(c.SpaceHint),
		Status: c.Status, Categories: cats.cats, Tagged: cats.tagged}
	if out.Categories == nil {
		out.Categories = []string{}
	}
	var sort assistantwire.CaptureSort
	if json.Unmarshal(c.Sort, &sort) == nil && sort != (assistantwire.CaptureSort{}) {
		out.Sort = &sort
	}
	var filed assistantwire.CaptureFiledTo
	if json.Unmarshal(c.FiledTo, &filed) == nil && filed.Ref != "" {
		out.FiledTo = &filed
	}
	return out
}
