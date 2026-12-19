package desktop

import "strings"

// EpitaxyPrefix opens a desktop session by its index local id. The index local
// id carries a "local_" marker that the shell validator strips before checking
// the underlying session id.
const EpitaxyPrefix = "claude://claude.ai/epitaxy/"

// LocalIDPrefix marks an epitaxy local id ("local_<session id>").
const LocalIDPrefix = "local_"

// ResumePrefix is the CLI/desktop resume link carrying a transcript id.
const ResumePrefix = "claude://resume?session="

// SessionLink builds the background-open link for a session's local id.
func SessionLink(localID string) string { return EpitaxyPrefix + localID }

// ValidSessionLink reports whether link is one of the two desktop session
// links whose id is a valid Persona session identifier. The Windows shell
// opener refuses anything else before touching the registry or shell.
func ValidSessionLink(link string) bool {
	if strings.HasPrefix(link, EpitaxyPrefix+LocalIDPrefix) &&
		validID(strings.TrimPrefix(link, EpitaxyPrefix+LocalIDPrefix)) {
		return true
	}
	return strings.HasPrefix(link, ResumePrefix) && validID(strings.TrimPrefix(link, ResumePrefix))
}
