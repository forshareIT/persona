package formats

import (
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

// Card coverage classifications aligned with connectorwire.ContentCoverage.
const (
	CardCoverageFull    = "full"
	CardCoveragePartial = "partial"
	CardCoverageOpaque  = "opaque"
)

// Card coverage reason codes for partial or opaque extractions.
const (
	CardReasonTruncated     = "card_truncated"
	CardReasonTitleOnly     = "card_title_only"
	CardReasonPartialBlocks = "card_partial_blocks"
	CardReasonOpaque        = "card_opaque"
	CardReasonEmpty         = "card_empty"
	CardReasonMediaOnly     = "media_only"
)

const (
	maxCardExtractDepth = 16
	maxCardExtractRunes = 4000
)

var (
	cardXMLOpenRe = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`<card(?:\s+title="([^"]*)")?\s*/?>`)
	})
	cardXMLCloseRe = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`</card>`)
	})
	bareCardPlaceholderRe = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)^(?:\[(?:卡片|card)\]\s*)+$`)
	})
	postEmbeddedMediaRe = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)<img\b[^>]*>|\[(?:image|图片|video|视频|audio|语音|file|文件)\]`)
	})
)

// CardText turns lark-cli's XML rendering of an interactive card (`<card title="…">body</card>`)
// into plain text while leaving plain strings without `<card` untouched.
func CardText(s string) string {
	text, _, _ := ExtractCardXML(s)
	return text
}

// ExtractCardXML parses lark-cli's `<card title="…">body</card>` (or self-closing `<card title="…"/>`)
// projection into visible text and classifies coverage (`full`, `partial`, or `opaque`) with a reason.
func ExtractCardXML(s string) (text, coverage, reason string) {
	if !strings.Contains(s, "<card") {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			return "", CardCoverageOpaque, CardReasonEmpty
		}
		if bareCardPlaceholderRe().MatchString(trimmed) {
			return trimmed, CardCoverageOpaque, CardReasonOpaque
		}
		clippedText, clipped := clipCardRunes(s, maxCardExtractRunes)
		if clipped {
			return clippedText, CardCoveragePartial, CardReasonTruncated
		}
		return clippedText, CardCoverageFull, ""
	}

	var lines []string
	hasTitle, hasBody := false, false
	addBody := func(seg string) {
		seg = cardXMLCloseRe().ReplaceAllString(seg, "\n")
		seg = html.UnescapeString(seg)
		for _, line := range strings.Split(seg, "\n") {
			if t := strings.TrimSpace(line); t != "" {
				hasBody = true
				lines = append(lines, t)
			}
		}
	}
	pos := 0
	for _, loc := range cardXMLOpenRe().FindAllStringSubmatchIndex(s, -1) {
		if loc[0] > pos {
			addBody(s[pos:loc[0]])
		}
		if loc[2] >= 0 && loc[3] >= 0 {
			if t := strings.TrimSpace(html.UnescapeString(s[loc[2]:loc[3]])); t != "" {
				hasTitle = true
				lines = append(lines, t)
			}
		}
		pos = loc[1]
	}
	if pos < len(s) {
		addBody(s[pos:])
	}
	if len(lines) == 0 {
		return "", CardCoverageOpaque, CardReasonEmpty
	}

	joined := strings.Join(lines, "\n")
	clippedText, clipped := clipCardRunes(joined, maxCardExtractRunes)
	switch {
	case clipped:
		return clippedText, CardCoveragePartial, CardReasonTruncated
	case hasTitle && !hasBody:
		return clippedText, CardCoveragePartial, CardReasonTitleOnly
	default:
		return clippedText, CardCoverageFull, ""
	}
}

// ExtractMessageCoverage classifies how much of a single message's visible content was extracted
// across interactive cards, rich posts, plain text, and media-only messages.
func ExtractMessageCoverage(msgType string, raw json.RawMessage) (coverage, reason string) {
	switch strings.ToLower(strings.TrimSpace(msgType)) {
	case "interactive":
		_, cov, r := ExtractCardText(raw)
		return cov, r
	case "post":
		return extractPostCoverage(raw)
	case "text":
		txt := rawPlainTextForCoverage(raw)
		trimmed := strings.TrimSpace(txt)
		if trimmed == "" {
			return "", ""
		}
		if bareCardPlaceholderRe().MatchString(trimmed) {
			return CardCoverageOpaque, CardReasonOpaque
		}
		if utf8.RuneCountInString(txt) > maxCardExtractRunes {
			return CardCoveragePartial, CardReasonTruncated
		}
		return CardCoverageFull, ""
	case "image", "file", "audio", "media", "video", "sticker":
		if strings.TrimSpace(ExtractMessageText(raw)) == "" {
			return CardCoverageOpaque, CardReasonMediaOnly
		}
		return CardCoveragePartial, CardReasonPartialBlocks
	default:
		return "", ""
	}
}

// MergeContentCoverage combines two message coverages by keeping the worst visibility
// (`opaque` > `partial` > `full` > `""`) and preserving the first matching worst reason.
func MergeContentCoverage(covA, reasonA, covB, reasonB string) (string, string) {
	if coverageSeverityRank(covB) > coverageSeverityRank(covA) {
		return covB, reasonB
	}
	return covA, reasonA
}

func coverageSeverityRank(cov string) int {
	switch cov {
	case CardCoverageOpaque:
		return 3
	case CardCoveragePartial:
		return 2
	case CardCoverageFull:
		return 1
	default:
		return 0
	}
}

func rawPlainTextForCoverage(raw json.RawMessage) string {
	val, str, isStr, ok := unwrapCardJSON(raw)
	if !ok {
		return ""
	}
	if isStr {
		return str
	}
	if m, ok := val.(map[string]any); ok {
		if s, ok := m["text"].(string); ok {
			return s
		}
	}
	return ExtractMessageText(raw)
}

func extractPostCoverage(raw json.RawMessage) (coverage, reason string) {
	val, str, isStr, ok := unwrapCardJSON(raw)
	if !ok {
		return CardCoverageOpaque, CardReasonMediaOnly
	}
	if isStr {
		trimmed := strings.TrimSpace(str)
		if trimmed == "" {
			return CardCoverageOpaque, CardReasonMediaOnly
		}
		if bareCardPlaceholderRe().MatchString(trimmed) {
			return CardCoverageOpaque, CardReasonOpaque
		}
		if postEmbeddedMediaRe().MatchString(str) {
			remaining := strings.TrimSpace(postEmbeddedMediaRe().ReplaceAllString(str, ""))
			if remaining == "" {
				return CardCoverageOpaque, CardReasonMediaOnly
			}
			return CardCoveragePartial, CardReasonPartialBlocks
		}
		if utf8.RuneCountInString(str) > maxCardExtractRunes {
			return CardCoveragePartial, CardReasonTruncated
		}
		return CardCoverageFull, ""
	}
	m, ok := val.(map[string]any)
	if !ok {
		return CardCoverageOpaque, CardReasonMediaOnly
	}
	post, ok := unwrapPostObject(m)
	if !ok {
		_, cov, r := ExtractCardMap(m)
		return cov, r
	}
	w := newCardWalker()
	if title, ok := post["title"].(string); ok {
		w.emit(title, false)
	}
	if paras, ok := post["content"].([]any); ok {
		for _, p := range paras {
			if elems, ok := p.([]any); ok {
				w.walkInlineSlice(elems, 1)
			}
		}
	}
	if len(w.parts) == 0 {
		return CardCoverageOpaque, CardReasonMediaOnly
	}
	switch {
	case w.truncated:
		return CardCoveragePartial, CardReasonTruncated
	case w.skippedUnsupported:
		return CardCoveragePartial, CardReasonPartialBlocks
	default:
		return CardCoverageFull, ""
	}
}

// ExtractCardText extracts visible text in deterministic reading order from a raw interactive
// card payload (XML projection, Schema 2.0, Schema 1.0, or compact received card JSON).
func ExtractCardText(raw json.RawMessage) (text, coverage, reason string) {
	val, str, isStr, ok := unwrapCardJSON(raw)
	if !ok {
		return "", CardCoverageOpaque, CardReasonEmpty
	}
	if isStr {
		return ExtractCardXML(str)
	}
	if m, ok := val.(map[string]any); ok {
		return ExtractCardMap(m)
	}
	w := newCardWalker()
	w.walkNode(val, 0, false)
	return w.result()
}

// ExtractCardMap extracts visible text in deterministic reading order from an already-unmarshaled
// interactive card object.
func ExtractCardMap(card map[string]any) (text, coverage, reason string) {
	if len(card) == 0 {
		return "", CardCoverageOpaque, CardReasonEmpty
	}
	w := newCardWalker()
	w.walkCardRoot(card, true)
	return w.result()
}

// ExtractCardBodyText extracts only the visible body lines (excluding header) from an
// already-unmarshaled interactive card object in deterministic slice order.
func ExtractCardBodyText(card map[string]any) string {
	if len(card) == 0 {
		return ""
	}
	w := newCardWalker()
	w.walkCardRoot(card, false)
	text, _, _ := w.result()
	return text
}

// ExtractMessageText extracts visible text from any raw Lark message content (plain text,
// rich post, XML card, or JSON interactive card) in deterministic order.
func ExtractMessageText(raw json.RawMessage) string {
	val, str, isStr, ok := unwrapCardJSON(raw)
	if !ok {
		return ""
	}
	if isStr {
		return CardText(str)
	}
	m, isMap := val.(map[string]any)
	if !isMap {
		w := newCardWalker()
		w.walkNode(val, 0, false)
		text, _, _ := w.result()
		return text
	}
	if isCardObject(m) {
		text, _, _ := ExtractCardMap(m)
		return text
	}
	if text, ok := m["text"].(string); ok {
		return CardText(text)
	}
	if post, ok := unwrapPostObject(m); ok {
		return extractPostText(post)
	}
	w := newCardWalker()
	w.walkFallbackMap(m, 0)
	text, _, _ := w.result()
	return text
}

// unwrapCardJSON unwraps a JSON string encoding nested JSON object/array at most once.
func unwrapCardJSON(raw json.RawMessage) (val any, str string, isStr bool, ok bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, "", false, false
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		inner := strings.TrimSpace(s)
		if strings.HasPrefix(inner, "{") || strings.HasPrefix(inner, "[") {
			var nested any
			if json.Unmarshal([]byte(inner), &nested) == nil {
				switch nested.(type) {
				case map[string]any, []any:
					return nested, "", false, true
				}
			}
		}
		return nil, s, true, true
	}
	var parsed any
	if json.Unmarshal(raw, &parsed) != nil {
		return nil, trimmed, true, true
	}
	if parsed == nil {
		return nil, "", false, false
	}
	if ps, ok := parsed.(string); ok {
		return nil, ps, true, true
	}
	return parsed, "", false, true
}

func isCardObject(m map[string]any) bool {
	for _, k := range []string{"schema", "header", "body", "elements", "i18n_elements"} {
		if _, ok := m[k]; ok {
			return true
		}
	}
	return false
}

func unwrapPostObject(m map[string]any) (map[string]any, bool) {
	if _, ok := m["content"].([]any); ok {
		return m, true
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if inner, ok := m[k].(map[string]any); ok {
			if _, ok := inner["content"].([]any); ok {
				return inner, true
			}
		}
	}
	return nil, false
}

func extractPostText(m map[string]any) string {
	w := newCardWalker()
	if title, ok := m["title"].(string); ok {
		w.emit(title, true)
	}
	if paras, ok := m["content"].([]any); ok {
		for _, p := range paras {
			if elems, ok := p.([]any); ok {
				w.walkInlineSlice(elems, 1)
			}
		}
	}
	text, _, _ := w.result()
	return text
}

type cardWalker struct {
	parts              []string
	runes              int
	hasHeaderText      bool
	hasBodyText        bool
	skippedUnsupported bool
	truncated          bool
}

func newCardWalker() *cardWalker {
	return &cardWalker{}
}

func (w *cardWalker) emit(text string, isHeader bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return
	}
	if w.truncated {
		return
	}
	add := utf8.RuneCountInString(trimmed)
	sep := 0
	if len(w.parts) > 0 {
		sep = 1
	}
	if w.runes+sep+add > maxCardExtractRunes {
		rem := maxCardExtractRunes - w.runes - sep
		if rem > 0 {
			clipped, _ := clipCardRunes(trimmed, rem)
			if clipped != "" {
				w.parts = append(w.parts, clipped)
				w.runes += sep + utf8.RuneCountInString(clipped)
				if isHeader {
					w.hasHeaderText = true
				} else {
					w.hasBodyText = true
				}
			}
		}
		w.truncated = true
		return
	}
	w.parts = append(w.parts, trimmed)
	w.runes += sep + add
	if isHeader {
		w.hasHeaderText = true
	} else {
		w.hasBodyText = true
	}
}

func (w *cardWalker) result() (text, coverage, reason string) {
	text = strings.Join(w.parts, "\n")
	if text == "" {
		if w.skippedUnsupported {
			return "", CardCoverageOpaque, CardReasonOpaque
		}
		return "", CardCoverageOpaque, CardReasonEmpty
	}
	switch {
	case w.truncated:
		return text, CardCoveragePartial, CardReasonTruncated
	case w.skippedUnsupported:
		return text, CardCoveragePartial, CardReasonPartialBlocks
	case w.hasHeaderText && !w.hasBodyText:
		return text, CardCoveragePartial, CardReasonTitleOnly
	default:
		return text, CardCoverageFull, ""
	}
}

func (w *cardWalker) walkCardRoot(m map[string]any, includeHeader bool) {
	if includeHeader {
		if title, ok := m["title"].(string); ok {
			w.emit(title, true)
		}
		if header, ok := m["header"].(map[string]any); ok {
			w.walkHeader(header)
		}
	}
	if body, ok := m["body"].(map[string]any); ok {
		if elems, ok := body["elements"].([]any); ok {
			w.walkElements(elems, 1)
		}
	}
	if elems, ok := m["elements"].([]any); ok {
		w.walkElements(elems, 1)
	} else if i18nElems, ok := m["i18n_elements"].(map[string]any); ok {
		w.walkI18nElements(i18nElems, 1)
	}
}

func (w *cardWalker) walkHeader(header map[string]any) {
	if title := cardTextField(header["title"]); title != "" {
		w.emit(title, true)
	}
	if subtitle := cardTextField(header["subtitle"]); subtitle != "" {
		w.emit(subtitle, true)
	}
	if tags, ok := header["text_tag_list"].([]any); ok {
		for _, rawTag := range tags {
			tagMap, ok := rawTag.(map[string]any)
			if !ok {
				continue
			}
			if txt := cardTextField(tagMap["text"]); txt != "" {
				w.emit(txt, true)
			}
		}
	}
}

func (w *cardWalker) walkI18nElements(m map[string]any, depth int) {
	for _, pref := range []string{"zh_cn", "en_us", "ja_jp"} {
		if elems, ok := m[pref].([]any); ok && len(elems) > 0 {
			w.walkElements(elems, depth)
			return
		}
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if elems, ok := m[k].([]any); ok && len(elems) > 0 {
			w.walkElements(elems, depth)
			return
		}
	}
}

func (w *cardWalker) walkElements(elems []any, depth int) {
	if depth > maxCardExtractDepth {
		w.truncated = true
		return
	}
	for _, item := range elems {
		if w.truncated {
			return
		}
		w.walkNode(item, depth, false)
	}
}

func (w *cardWalker) walkNode(v any, depth int, isHeader bool) {
	if w.truncated {
		return
	}
	if depth > maxCardExtractDepth {
		w.truncated = true
		return
	}
	switch x := v.(type) {
	case []any:
		w.walkInlineSlice(x, depth+1)
	case map[string]any:
		w.walkElementMap(x, depth, isHeader)
	case string:
		w.emit(x, isHeader)
	}
}

func (w *cardWalker) walkElementMap(m map[string]any, depth int, isHeader bool) {
	tag := strings.ToLower(strings.TrimSpace(stringField(m, "tag")))
	if isInteractiveControlTag(tag) {
		return
	}
	if isUnsupportedVisualTag(tag) {
		w.skippedUnsupported = true
		return
	}
	switch tag {
	case "markdown", "lark_md", "plain_text", "text", "md", "code_block":
		w.emit(firstNonEmptyStr(stringField(m, "content"), stringField(m, "text")), isHeader)
	case "a":
		w.emit(formatLinkNode(m), isHeader)
	case "at":
		w.emit(formatAtNode(m), isHeader)
	case "emotion":
		if et := stringField(m, "emoji_type"); et != "" {
			w.emit(":"+et+":", isHeader)
		}
	case "person":
		if name := firstNonEmptyStr(stringField(m, "user_name"), stringField(m, "name")); name != "" {
			w.emit(name, isHeader)
		}
	case "person_list":
		if list, ok := m["persons"].([]any); ok {
			var names []string
			for _, p := range list {
				if pm, ok := p.(map[string]any); ok {
					if name := firstNonEmptyStr(stringField(pm, "user_name"), stringField(pm, "name")); name != "" {
						names = append(names, name)
					}
				}
			}
			if len(names) > 0 {
				w.emit(strings.Join(names, ", "), isHeader)
			}
		}
	case "div":
		// Emit div text and fields strictly in slice order; explicitly ignore div.extra.
		if txt := cardTextField(m["text"]); txt != "" {
			w.emit(txt, isHeader)
		}
		if fields, ok := m["fields"].([]any); ok {
			for _, f := range fields {
				if fm, ok := f.(map[string]any); ok {
					if txt := cardTextField(fm["text"]); txt != "" {
						w.emit(txt, isHeader)
					}
				}
			}
		}
	case "note":
		if elems, ok := m["elements"].([]any); ok {
			w.walkInlineSlice(elems, depth+1)
		}
	case "column_set":
		if cols, ok := m["columns"].([]any); ok {
			for _, col := range cols {
				w.walkNode(col, depth+1, isHeader)
			}
		}
	case "column":
		if elems, ok := m["elements"].([]any); ok {
			w.walkElements(elems, depth+1)
		}
	case "collapsible_panel":
		if hdr, ok := m["header"].(map[string]any); ok {
			if title := cardTextField(hdr["title"]); title != "" {
				w.emit(title, isHeader)
			}
			if subtitle := cardTextField(hdr["subtitle"]); subtitle != "" {
				w.emit(subtitle, isHeader)
			}
		}
		if elems, ok := m["elements"].([]any); ok {
			w.walkElements(elems, depth+1)
		}
	case "table":
		w.walkTable(m)
	case "":
		w.walkUntaggedMap(m, depth, isHeader)
	default:
		// Unknown tag: traverse explicit visible sub-elements if present, otherwise mark unsupported.
		before := len(w.parts)
		if elems, ok := m["elements"].([]any); ok {
			w.walkElements(elems, depth+1)
		} else if txt := firstNonEmptyStr(cardTextField(m["text"]), cardTextField(m["content"])); txt != "" {
			w.emit(txt, isHeader)
		}
		if len(w.parts) == before && !w.truncated {
			w.skippedUnsupported = true
		}
	}
}

func (w *cardWalker) walkUntaggedMap(m map[string]any, depth int, isHeader bool) {
	if txt := firstNonEmptyStr(cardTextField(m["title"]), cardTextField(m["subtitle"])); txt != "" {
		w.emit(txt, isHeader)
	}
	if txt := firstNonEmptyStr(cardTextField(m["content"]), cardTextField(m["text"])); txt != "" {
		w.emit(txt, isHeader)
	}
	if elems, ok := m["elements"].([]any); ok {
		w.walkElements(elems, depth+1)
	}
	if fields, ok := m["fields"].([]any); ok {
		for _, f := range fields {
			w.walkNode(f, depth+1, isHeader)
		}
	}
	if cols, ok := m["columns"].([]any); ok {
		for _, col := range cols {
			w.walkNode(col, depth+1, isHeader)
		}
	}
}

func (w *cardWalker) walkFallbackMap(m map[string]any, depth int) {
	if depth > maxCardExtractDepth || w.truncated {
		if depth > maxCardExtractDepth {
			w.truncated = true
		}
		return
	}
	for _, k := range []string{"title", "text", "content"} {
		if s, ok := m[k].(string); ok {
			w.emit(s, k == "title")
		}
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		if isHiddenCardKey(k) {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		switch child := m[k].(type) {
		case map[string]any:
			w.walkFallbackMap(child, depth+1)
		case []any:
			for _, item := range child {
				if cm, ok := item.(map[string]any); ok {
					w.walkFallbackMap(cm, depth+1)
				}
			}
		}
	}
}

func (w *cardWalker) walkInlineSlice(elems []any, depth int) {
	if depth > maxCardExtractDepth {
		w.truncated = true
		return
	}
	var line strings.Builder
	for _, item := range elems {
		if w.truncated {
			return
		}
		m, ok := item.(map[string]any)
		if !ok {
			if sub, ok := item.([]any); ok {
				if line.Len() > 0 {
					w.emit(line.String(), false)
					line.Reset()
				}
				w.walkInlineSlice(sub, depth+1)
			}
			continue
		}
		tag := strings.ToLower(strings.TrimSpace(stringField(m, "tag")))
		if isInteractiveControlTag(tag) {
			continue
		}
		if isUnsupportedVisualTag(tag) {
			w.skippedUnsupported = true
			continue
		}
		var piece string
		switch tag {
		case "text", "plain_text", "lark_md", "markdown", "md", "code_block":
			piece = firstNonEmptyStr(stringField(m, "content"), stringField(m, "text"))
		case "a":
			piece = formatLinkNode(m)
		case "at":
			piece = formatAtNode(m)
		case "emotion":
			if et := stringField(m, "emoji_type"); et != "" {
				piece = ":" + et + ":"
			}
		case "person":
			piece = firstNonEmptyStr(stringField(m, "user_name"), stringField(m, "name"))
		default:
			if line.Len() > 0 {
				w.emit(line.String(), false)
				line.Reset()
			}
			w.walkElementMap(m, depth, false)
			continue
		}
		if piece == "" {
			continue
		}
		if line.Len() > 0 && needsInlineSpace(line.String(), piece) {
			line.WriteByte(' ')
		}
		line.WriteString(piece)
	}
	if line.Len() > 0 {
		w.emit(line.String(), false)
	}
}

func (w *cardWalker) walkTable(m map[string]any) {
	rawCols, _ := m["columns"].([]any)
	type colDef struct {
		name  string
		label string
	}
	cols := make([]colDef, 0, len(rawCols))
	headers := make([]string, 0, len(rawCols))
	for _, rc := range rawCols {
		cm, ok := rc.(map[string]any)
		if !ok {
			continue
		}
		name := stringField(cm, "name")
		label := firstNonEmptyStr(stringField(cm, "display_name"), name)
		cols = append(cols, colDef{name: name, label: label})
		if label != "" {
			headers = append(headers, label)
		}
	}
	if len(headers) > 0 {
		w.emit(strings.Join(headers, " | "), false)
	}
	rawRows, _ := m["rows"].([]any)
	for _, rr := range rawRows {
		if w.truncated {
			return
		}
		rm, ok := rr.(map[string]any)
		if !ok {
			continue
		}
		cells := make([]string, 0, len(cols))
		if len(cols) > 0 {
			for _, col := range cols {
				if cell := formatTableCell(rm[col.name]); cell != "" {
					cells = append(cells, cell)
				}
			}
		} else {
			keys := make([]string, 0, len(rm))
			for k := range rm {
				if !isHiddenCardKey(k) {
					keys = append(keys, k)
				}
			}
			sort.Strings(keys)
			for _, k := range keys {
				if cell := formatTableCell(rm[k]); cell != "" {
					cells = append(cells, cell)
				}
			}
		}
		if len(cells) > 0 {
			w.emit(strings.Join(cells, " | "), false)
		}
	}
}

func formatTableCell(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	case map[string]any:
		return firstNonEmptyStr(cardTextField(x), stringField(x, "user_name"), stringField(x, "name"))
	case []any:
		parts := make([]string, 0, len(x))
		for _, item := range x {
			if s := formatTableCell(item); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ", ")
	case nil:
		return ""
	default:
		return strings.TrimSpace(fmt.Sprint(x))
	}
}

func isInteractiveControlTag(tag string) bool {
	switch tag {
	case "action", "button",
		"select_static", "select_person", "multi_select_static", "multi_select_person",
		"picker_datetime", "date_picker", "picker_time",
		"overflow", "input", "form", "checker",
		"hr", "divider", "standard_icon":
		return true
	}
	return false
}

func isUnsupportedVisualTag(tag string) bool {
	switch tag {
	case "img", "image", "img_combination", "chart", "video", "audio", "file", "media":
		return true
	}
	return false
}

func isHiddenCardKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "value", "extra", "behaviors", "callback", "confirm", "actions", "icon", "ud_icon", "style", "config", "hover_tips":
		return true
	}
	return false
}

func cardTextField(v any) string {
	return cardTextFieldDepth(v, 0)
}

func cardTextFieldDepth(v any, depth int) string {
	if depth > 4 {
		return ""
	}
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case map[string]any:
		if s := firstNonEmptyStr(stringField(x, "content"), stringField(x, "text")); s != "" {
			return s
		}
		if sub, ok := x["text"].(map[string]any); ok {
			if s := cardTextFieldDepth(sub, depth+1); s != "" {
				return s
			}
		}
		if sub, ok := x["content"].(map[string]any); ok {
			if s := cardTextFieldDepth(sub, depth+1); s != "" {
				return s
			}
		}
		return ""
	default:
		return ""
	}
}

func stringField(m map[string]any, key string) string {
	if s, ok := m[key].(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func formatLinkNode(m map[string]any) string {
	text := firstNonEmptyStr(stringField(m, "text"), stringField(m, "content"))
	href := stringField(m, "href")
	if text != "" && href != "" && href != text {
		return text + " (" + href + ")"
	}
	return firstNonEmptyStr(text, href)
}

func formatAtNode(m map[string]any) string {
	uid := strings.ToLower(firstNonEmptyStr(stringField(m, "user_id"), stringField(m, "open_id")))
	if uid == "all" {
		return "@all"
	}
	name := firstNonEmptyStr(stringField(m, "user_name"), stringField(m, "name"))
	if name == "" {
		return ""
	}
	return "@" + strings.TrimPrefix(name, "@")
}

func needsInlineSpace(prev, next string) bool {
	if prev == "" || next == "" {
		return false
	}
	last, _ := utf8.DecodeLastRuneInString(prev)
	first, _ := utf8.DecodeRuneInString(next)
	if strings.ContainsRune(" \t\n([{\"'（【", last) || strings.ContainsRune(" \t\n.,;:!?)]}\"'，。！？；：）】", first) {
		return false
	}
	return true
}

func clipCardRunes(s string, limit int) (string, bool) {
	if limit <= 0 || utf8.RuneCountInString(s) <= limit {
		return s, false
	}
	i := 0
	for count := 0; count < limit && i < len(s); count++ {
		_, size := utf8.DecodeRuneInString(s[i:])
		i += size
	}
	return strings.TrimSpace(s[:i]), true
}
