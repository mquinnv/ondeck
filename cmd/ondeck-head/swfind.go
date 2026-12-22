package main

import (
	"strconv"
	"strings"
)

// Session-name ranking, left from the lobby's old find mode (`/`, now the
// palette): swFindPRRank still scores PR numbers for the palette
// (switcherSessionScore).

// swFindPRRank scores how well a session's PR number matches query, lower is
// better, -1 for no match: 0 the exact number, 1 a prefix of it ("#12" finds
// #123). A leading "#" is optional, so "123" and "#123" both work. Digits
// only — no substring or subsequence, since "2" would then hit every PR with
// a 2 in it. A bare "#" matches every session with a PR, at the weakest rank.
func swFindPRRank(pr int, query string) int {
	if pr <= 0 || query == "" {
		return -1
	}
	q := strings.TrimPrefix(query, "#")
	if q == "" {
		if query == "#" {
			return 3
		}
		return -1
	}
	for _, r := range q {
		if r < '0' || r > '9' {
			return -1
		}
	}
	n := strconv.Itoa(pr)
	switch {
	case n == q:
		return 0
	case strings.HasPrefix(n, q):
		return 1
	}
	return -1
}
