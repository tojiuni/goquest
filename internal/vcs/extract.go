package vcs

import "regexp"

// titleNameTokenRe is the unanchored form of the title_name format
// ^[a-z][a-z0-9]*(-[a-z0-9]+)+$ used to scan tokens out of free text.
var titleNameTokenRe = regexp.MustCompile(`[a-z][a-z0-9]*(?:-[a-z0-9]+)+`)

// ExtractTitleNames returns the distinct title_name-shaped tokens found across
// all input texts, in first-seen order.
func ExtractTitleNames(texts ...string) []string {
	seen := map[string]bool{}
	var out []string
	for _, t := range texts {
		for _, m := range titleNameTokenRe.FindAllString(t, -1) {
			if !seen[m] {
				seen[m] = true
				out = append(out, m)
			}
		}
	}
	return out
}

// refsLineRe matches a "Refs:" line (case-insensitive) in free text; group 1 is
// the rest of the line, where the title_name tokens are.
// The optional list marker covers "- Refs:", "* Refs:", "+ Refs:" and "1. Refs:"
// bullets, which is how PR bodies usually carry it.
var refsLineRe = regexp.MustCompile(`(?im)^[ \t]*(?:(?:[-*+]|\d+\.)[ \t]+)?refs[ \t]*:[ \t]*(.*)$`)

// ExtractRefsTitleNames returns the title_name tokens named on "Refs:" lines
// across the input texts. A Refs line marks the ticket as link-only: it is
// linked but never transitioned, even when the branch also carries its
// title_name (see resolveTickets).
func ExtractRefsTitleNames(texts ...string) []string {
	var lines []string
	for _, t := range texts {
		for _, m := range refsLineRe.FindAllStringSubmatch(t, -1) {
			lines = append(lines, m[1])
		}
	}
	return ExtractTitleNames(lines...)
}
