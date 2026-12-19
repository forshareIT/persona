package voicelint

import (
	"strings"

	"github.com/nwverse/persona/server/internal/lazyre"
)

var (
	groundingURLRe        = lazyre.New(`(?i)\bhttps?://[^\s<>\[\]()"'，。！？；：、]+`) // i18n-ignore: matches external URLs bounded by ASCII/CJK punctuation
	groundingUUIDRe       = lazyre.New(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	groundingHyphenKeyRe  = lazyre.New(`\b([A-Z]{2,10})-(\d{2,10})\b`)
	groundingCompactIncRe = lazyre.New(`(?i)\b(?:INC|ONC|ONCALL|TICKET|JIRA)[-_]?\d{2,12}\b`)
	groundingHashIDRe     = lazyre.New(`(?:\A|[^A-Za-z0-9_])(#\d{4,10})\b`)
	// i18n-ignore: captures unambiguous labeled ticket/incident/cluster/workorder IDs across en/zh
	groundingUnambigLabeledIDRe = lazyre.New(`(?i)(?:\b(?:ticket|incident|cluster|workorder)|工单(?:号|编号)?|事件(?:号|编号)?|单号|订单号|集群|变更单|故障单|告警单)\s*(?:id|no\.?|#|号|编号)?\s*[:：#]?\s*([A-Za-z0-9][A-Za-z0-9_.-]{1,47})`)
	// Ambiguous English words require an explicit ID indicator (id / no. / # / : / ：) before the value.
	groundingAmbigLabeledIDRe  = lazyre.New(`(?i)\b(?:case|order|change|issue|alert)\s*(?:(?:\bid\b|\bno\.?)\s*[:：#]?|[:：#])\s*([A-Za-z0-9][A-Za-z0-9_.-]{1,47})`)
	groundingPrefixedIDRe      = lazyre.New(`(?i)\b([a-z]{2,8}_[A-Za-z0-9][A-Za-z0-9_-]{3,47})\b`)
	groundingHyphenResourceRe  = lazyre.New(`(?i)\b([a-z][a-z0-9]{1,12}(?:-[a-z0-9]{1,12}){2,4})\b`)
	groundingHexHashRe         = lazyre.New(`(?i)\b([0-9a-f]{8,64})\b`)
	groundingServiceRe         = lazyre.New(`\b([a-z][a-z0-9_-]{1,24}\.[a-z][a-z0-9_-]{1,24}\.[a-z][a-z0-9_-]{1,24}(?:\.[a-z][a-z0-9_-]{1,24})*)\b`)
	groundingSeverityRe        = lazyre.New(`(?i)\b(P[0-3]|SEV[- ]?[0-3])\b`)
	groundingDateLikeRe        = lazyre.New(`^\d{4}[-./]\d{1,2}[-./]\d{1,2}$`)
	groundingSlashDatePrefixRe = lazyre.New(`^\d{4}/\d{1,2}/\d{1,2}(?:\b|[^0-9])`)
	groundingTimePrefixRe      = lazyre.New(`^\d{1,2}:\d{2}(?::\d{2})?(?:\b|[^0-9])`)
	groundingDurationSizeRe    = lazyre.New(`(?i)^\d+(?:\.\d+)?(?:ms|s|m|h|d|px|kb|mb|gb|tb)$`)
	groundingOrdinalRe         = lazyre.New(`(?i)^\d+(?:st|nd|rd|th)$`)
	groundingVersionRe         = lazyre.New(`(?i)^v?\d+\.\d+(?:\.\d+)?$`)
)

var groundingTechAcronymAllow = map[string]bool{
	"AES": true, "ANSI": true, "API": true, "ASCII": true, "BASE": true,
	"CLI": true, "CORS": true, "COVID": true, "CPU": true, "CSS": true,
	"ECDSA": true, "GB": true, "GPU": true, "GRPC": true, "HMAC": true,
	"HTML": true, "HTTP": true, "IEEE": true, "IP": true, "ISO": true,
	"JSON": true, "JWT": true, "KB": true, "MB": true, "MD": true,
	"OAUTH": true, "PBKDF": true, "RAM": true, "REST": true, "RFC": true,
	"RSA": true, "SDK": true, "SHA": true, "SQL": true, "SSL": true,
	"TCP": true, "TLS": true, "UDP": true, "UTF": true, "X86": true,
	"XML": true, "YAML": true,
}

var groundingCommonMultiExt = []string{
	".tar.gz", ".tar.bz2", ".tar.xz",
	".min.js", ".min.css", ".d.ts",
	".pb.go", ".gen.go", ".test.go",
	".test.ts", ".spec.ts", ".test.js", ".spec.js",
	".config.js", ".config.ts", ".config.json",
	".module.css", ".lock.json", ".schema.json",
}

type groundingSpan struct {
	start int
	end   int
}

func spanOverlaps(spans []groundingSpan, start, end int) bool {
	for _, s := range spans {
		if start < s.end && end > s.start {
			return true
		}
	}
	return false
}

// ExtractGroundingIdentifiers returns deduplicated high-specificity external identifiers found
// in text (ticket/incident/order/cluster IDs, UUIDs, prefixed opaque IDs, hyphenated resource IDs,
// hex hashes, dotted service triples, external URLs, and explicit P0-P3/SEV0-SEV3 severity tokens).
// Dates, times, plain small numbers, percentages, durations/sizes, ordinals, version numbers,
// common filenames, and ordinary replies return empty.
func ExtractGroundingIdentifiers(text string) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	add := func(tok string) {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			return
		}
		key := strings.ToLower(tok)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, tok)
	}

	var urlSpans []groundingSpan
	for _, loc := range groundingURLRe.FindAllStringIndex(text, -1) {
		raw := trimURLTrailingPunct(text[loc[0]:loc[1]])
		if raw == "" {
			continue
		}
		end := loc[0] + len(raw)
		urlSpans = append(urlSpans, groundingSpan{start: loc[0], end: end})
		add(raw)
	}

	var uuidSpans []groundingSpan
	for _, loc := range groundingUUIDRe.FindAllStringIndex(text, -1) {
		if spanOverlaps(urlSpans, loc[0], loc[1]) {
			continue
		}
		uuidSpans = append(uuidSpans, groundingSpan{start: loc[0], end: loc[1]})
		add(text[loc[0]:loc[1]])
	}

	var keySpans []groundingSpan
	for _, m := range groundingHyphenKeyRe.FindAllStringSubmatchIndex(text, -1) {
		if spanOverlaps(urlSpans, m[0], m[1]) || spanOverlaps(uuidSpans, m[0], m[1]) {
			continue
		}
		prefix := text[m[2]:m[3]]
		if groundingTechAcronymAllow[prefix] {
			continue
		}
		keySpans = append(keySpans, groundingSpan{start: m[0], end: m[1]})
		add(text[m[0]:m[1]])
	}

	for _, loc := range groundingCompactIncRe.FindAllStringIndex(text, -1) {
		if spanOverlaps(urlSpans, loc[0], loc[1]) || spanOverlaps(uuidSpans, loc[0], loc[1]) {
			continue
		}
		keySpans = append(keySpans, groundingSpan{start: loc[0], end: loc[1]})
		add(text[loc[0]:loc[1]])
	}

	for _, m := range groundingHashIDRe.FindAllStringSubmatchIndex(text, -1) {
		if spanOverlaps(urlSpans, m[2], m[3]) {
			continue
		}
		keySpans = append(keySpans, groundingSpan{start: m[2], end: m[3]})
		add(text[m[2]:m[3]])
	}

	addLabeled := func(matches [][]int) {
		for _, m := range matches {
			if spanOverlaps(urlSpans, m[2], m[3]) || spanOverlaps(uuidSpans, m[2], m[3]) || spanOverlaps(keySpans, m[2], m[3]) {
				continue
			}
			rawEnd := m[3]
			tok := strings.TrimRight(text[m[2]:rawEnd], ".,;:!?")
			if tok == "" {
				continue
			}
			end := m[2] + len(tok)
			if end < len(text) && text[end] == '%' {
				continue
			}
			if groundingSlashDatePrefixRe.MatchString(text[m[2]:]) || groundingTimePrefixRe.MatchString(text[m[2]:]) {
				continue
			}
			if !hasASCIIDigit(tok) || isNoiseLabeledValue(tok) {
				continue
			}
			keySpans = append(keySpans, groundingSpan{start: m[2], end: end})
			add(tok)
		}
	}
	addLabeled(groundingUnambigLabeledIDRe.FindAllStringSubmatchIndex(text, -1))
	addLabeled(groundingAmbigLabeledIDRe.FindAllStringSubmatchIndex(text, -1))

	for _, m := range groundingPrefixedIDRe.FindAllStringSubmatchIndex(text, -1) {
		if spanOverlaps(urlSpans, m[2], m[3]) || spanOverlaps(keySpans, m[2], m[3]) {
			continue
		}
		tok := text[m[2]:m[3]]
		_, suffix, ok := strings.Cut(tok, "_")
		if !ok || !hasASCIIDigit(suffix) {
			continue
		}
		keySpans = append(keySpans, groundingSpan{start: m[2], end: m[3]})
		add(tok)
	}

	for _, m := range groundingHyphenResourceRe.FindAllStringSubmatchIndex(text, -1) {
		if spanOverlaps(urlSpans, m[2], m[3]) || spanOverlaps(uuidSpans, m[2], m[3]) || spanOverlaps(keySpans, m[2], m[3]) {
			continue
		}
		tok := text[m[2]:m[3]]
		head, rest, ok := strings.Cut(tok, "-")
		if !ok || groundingTechAcronymAllow[strings.ToUpper(head)] || !hasASCIIDigit(rest) {
			continue
		}
		keySpans = append(keySpans, groundingSpan{start: m[2], end: m[3]})
		add(tok)
	}

	for _, m := range groundingHexHashRe.FindAllStringSubmatchIndex(text, -1) {
		if spanOverlaps(urlSpans, m[2], m[3]) || spanOverlaps(uuidSpans, m[2], m[3]) || spanOverlaps(keySpans, m[2], m[3]) {
			continue
		}
		tok := text[m[2]:m[3]]
		if !hasASCIIDigit(tok) || !hasASCIIHexLetter(tok) {
			continue
		}
		add(tok)
	}

	for _, m := range groundingServiceRe.FindAllStringSubmatchIndex(text, -1) {
		if spanOverlaps(urlSpans, m[2], m[3]) {
			continue
		}
		tok := text[m[2]:m[3]]
		if isCommonMultiExtFilename(tok) {
			continue
		}
		add(tok)
	}

	for _, m := range groundingSeverityRe.FindAllStringSubmatchIndex(text, -1) {
		if spanOverlaps(urlSpans, m[2], m[3]) {
			continue
		}
		add(text[m[2]:m[3]])
	}

	return out
}

func isNoiseLabeledValue(tok string) bool {
	return groundingDateLikeRe.MatchString(tok) ||
		groundingDurationSizeRe.MatchString(tok) ||
		groundingOrdinalRe.MatchString(tok) ||
		groundingVersionRe.MatchString(tok)
}

// UngroundedIdentifiers returns every high-specificity identifier extracted from candidate that
// does not appear (case-insensitively with proper boundaries) in verifiedSources. Only direct
// verified current-item evidence (never KB or background history) should be passed.
func UngroundedIdentifiers(candidate string, verifiedSources ...string) []string {
	ids := ExtractGroundingIdentifiers(candidate)
	if len(ids) == 0 {
		return nil
	}
	verifiedLow := strings.ToLower(strings.Join(verifiedSources, "\n"))
	var missing []string
	for _, tok := range ids {
		if !isIdentifierGrounded(tok, verifiedLow) {
			missing = append(missing, tok)
		}
	}
	return missing
}

func isIdentifierGrounded(tok, verifiedLow string) bool {
	if verifiedLow == "" {
		return false
	}
	low := strings.ToLower(strings.TrimSpace(tok))
	if low == "" {
		return true
	}
	if sevDigit, ok := severityDigit(low); ok {
		for _, variant := range []string{"p" + sevDigit, "sev" + sevDigit, "sev-" + sevDigit, "sev " + sevDigit} {
			if containsWordBounded(verifiedLow, variant) {
				return true
			}
		}
		return false
	}
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
		return containsURLBounded(verifiedLow, strings.TrimRight(low, "/"))
	}
	if strings.HasPrefix(low, "#") && groundingAllDigits(low[1:]) {
		return containsDigitBounded(verifiedLow, low[1:])
	}
	if groundingAllDigits(low) {
		return containsDigitBounded(verifiedLow, low)
	}
	return containsWordBounded(verifiedLow, low)
}

func severityDigit(low string) (string, bool) {
	if len(low) == 2 && low[0] == 'p' && low[1] >= '0' && low[1] <= '3' {
		return low[1:2], true
	}
	if strings.HasPrefix(low, "sev") {
		rest := strings.TrimPrefix(low, "sev")
		rest = strings.TrimLeft(rest, "- ")
		if len(rest) == 1 && rest[0] >= '0' && rest[0] <= '3' {
			return rest, true
		}
	}
	return "", false
}

func containsWordBounded(haystack, needle string) bool {
	if needle == "" {
		return false
	}
	offset := 0
	for {
		idx := strings.Index(haystack[offset:], needle)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(needle)
		leftOK := start == 0 || !groundingWordByte(haystack[start-1])
		rightOK := end == len(haystack) || !groundingWordByte(haystack[end])
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
}

func containsURLBounded(haystack, needle string) bool {
	if needle == "" {
		return false
	}
	offset := 0
	for {
		idx := strings.Index(haystack[offset:], needle)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(needle)
		leftOK := start == 0 || !groundingWordByte(haystack[start-1])
		if end < len(haystack) && haystack[end] == '/' {
			end++
		}
		rightOK := end == len(haystack) || !isURLContByte(haystack, end)
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
}

func isURLContByte(s string, pos int) bool {
	b := s[pos]
	if groundingWordByte(b) {
		return true
	}
	switch b {
	case '-', '/', '?', '#', '=', '&', '%', '~', '+', '@', ':':
		return true
	case '.':
		return pos+1 < len(s) && groundingWordByte(s[pos+1])
	}
	return false
}

func containsDigitBounded(haystack, digits string) bool {
	if digits == "" {
		return false
	}
	offset := 0
	for {
		idx := strings.Index(haystack[offset:], digits)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(digits)
		leftOK := start == 0 || !isASCIIDigitByte(haystack[start-1])
		rightOK := end == len(haystack) || !isASCIIDigitByte(haystack[end])
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
}

func groundingWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func isASCIIDigitByte(b byte) bool {
	return b >= '0' && b <= '9'
}

func groundingAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if !isASCIIDigitByte(s[i]) {
			return false
		}
	}
	return true
}

func hasASCIIDigit(s string) bool {
	for i := range len(s) {
		if isASCIIDigitByte(s[i]) {
			return true
		}
	}
	return false
}

func hasASCIIHexLetter(s string) bool {
	for i := range len(s) {
		c := s[i]
		if (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') {
			return true
		}
	}
	return false
}

func isCommonMultiExtFilename(tok string) bool {
	low := strings.ToLower(tok)
	for _, ext := range groundingCommonMultiExt {
		if strings.HasSuffix(low, ext) {
			return true
		}
	}
	return false
}

func trimURLTrailingPunct(raw string) string {
	return strings.TrimRight(raw, ".,;)]}!?'\"`")
}
