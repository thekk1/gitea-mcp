package search

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	gitea_sdk "gitea.dev/sdk"
)

// A term is found as a whole: "-", "_" and white space between the words of a name are the same, case does
// not matter, and a version ("web app 1.2.2") may stand apart from the name, but within nearChars characters.
const (
	nearChars       = 500
	contextChars    = 120
	commentIssues   = 15
	commentRequests = 2
	wordsApart      = "words apart"
)

var (
	separators = regexp.MustCompile(`[\s_-]+`)
	quotes     = regexp.MustCompile(`["'„“”‚‘’]`)
	version    = regexp.MustCompile(`^[vV]?(\d+(?:\.\d+)+)$`)
)

type termPart struct {
	re      *regexp.Regexp
	version bool
}

func termWords(term string) []string {
	return strings.FieldsFunc(quotes.ReplaceAllString(term, " "), func(r rune) bool {
		return unicode.IsSpace(r) || r == '-' || r == '_'
	})
}

// nameSpellings lists the term as given and with each separator, for a search that compares names literally.
func nameSpellings(term string) []string {
	term = strings.TrimSpace(quotes.ReplaceAllString(term, ""))
	out := []string{term}
	if words := termWords(term); len(words) > 1 && !strings.Contains(term, "/") {
		for _, sep := range []string{"-", "_", " "} {
			if spelling := strings.Join(words, sep); spelling != term {
				out = append(out, spelling)
			}
		}
	}
	return out
}

func termParts(term string) []termPart {
	var names []string
	var parts []termPart
	for _, word := range termWords(term) {
		if m := version.FindStringSubmatch(word); m != nil {
			parts = append(parts, termPart{regexp.MustCompile(regexp.QuoteMeta(m[1])), true})
		} else {
			names = append(names, regexp.QuoteMeta(word))
		}
	}
	if len(names) > 0 {
		name := termPart{regexp.MustCompile(`(?i)` + strings.Join(names, `[\s_-]+`)), false}
		parts = append([]termPart{name}, parts...)
	}
	return parts
}

// matches returns the places of a part that begin and end at a word boundary; "1.2" is not found in "1.2.2".
func (p termPart) matches(text string) [][2]int {
	var out [][2]int
	for pos := 0; pos < len(text); {
		m := p.re.FindStringIndex(text[pos:])
		if m == nil {
			break
		}
		start, end := pos+m[0], pos+m[1]
		before, _ := utf8.DecodeLastRuneInString(text[:start])
		after, size := utf8.DecodeRuneInString(text[end:])
		var ok bool
		if p.version {
			next, _ := utf8.DecodeRuneInString(text[end+size:])
			ok = !unicode.IsDigit(before) && before != '.' && !unicode.IsDigit(after) &&
				!(after == '.' && unicode.IsDigit(next))
		} else {
			ok = !isWord(before) && !isWord(after)
		}
		if ok {
			out = append(out, [2]int{start, end})
		}
		_, size = utf8.DecodeRuneInString(text[start:])
		pos = start + size
	}
	return out
}

func isWord(r rune) bool {
	return r != utf8.RuneError && (unicode.IsLetter(r) || unicode.IsNumber(r))
}

// passage returns the shortest piece of text that holds every part, with some context, or "".
func passage(text string, parts []termPart) string {
	if len(parts) == 0 {
		return ""
	}
	text = strings.Join(strings.Fields(text), " ")
	type hit struct{ start, end, part int }
	var hits []hit
	for i, part := range parts {
		for _, m := range part.matches(text) {
			hits = append(hits, hit{m[0], m[1], i})
		}
	}
	sort.Slice(hits, func(a, b int) bool { return hits[a].start < hits[b].start })
	last := map[int]hit{}
	bestStart, bestEnd := -1, -1
	for _, h := range hits {
		last[h.part] = h
		if len(last) < len(parts) {
			continue
		}
		start, end := h.start, h.end
		for _, l := range last {
			start, end = min(start, l.start), max(end, l.end)
		}
		if utf8.RuneCountInString(text[start:end]) <= nearChars && (bestStart < 0 || end-start < bestEnd-bestStart) {
			bestStart, bestEnd = start, end
		}
	}
	if bestStart < 0 {
		return ""
	}
	before, after := []rune(text[:bestStart]), []rune(text[bestEnd:])
	head, tail := "", ""
	if len(before) > contextChars {
		before, head = before[len(before)-contextChars:], "…"
	}
	if len(after) > contextChars {
		after, tail = after[:contextChars], "…"
	}
	return head + string(before) + text[bestStart:bestEnd] + string(after) + tail
}

// locateTerm adds found_in and passage to each hit. Gitea's index says that an issue holds the words, not where.
// The comments of the first commentIssues hits without the term in title and body are read as well.
func locateTerm(ctx context.Context, client *gitea_sdk.Client, issues []*gitea_sdk.Issue, out []map[string]any, query string) {
	parts := termParts(query)
	if len(parts) == 0 {
		return
	}
	gate := make(chan struct{}, commentRequests)
	var wg sync.WaitGroup
	row, asked := 0, 0
	for _, issue := range issues {
		if issue == nil {
			continue // slimIssues leaves these out too
		}
		entry := out[row]
		row++
		if p := passage(issue.Title, parts); p != "" {
			entry["found_in"] = "title"
			continue
		}
		if p := passage(issue.Body, parts); p != "" {
			entry["found_in"], entry["passage"] = "body", p
			continue
		}
		if issue.Comments == 0 || issue.Repository == nil {
			entry["found_in"] = wordsApart
			continue
		}
		if asked == commentIssues {
			entry["found_in"] = "not checked: comments"
			continue
		}
		asked++
		wg.Add(1)
		go func() {
			defer wg.Done()
			gate <- struct{}{}
			defer func() { <-gate }()
			entry["found_in"] = wordsApart
			owner, repo, _ := strings.Cut(issue.Repository.FullName, "/")
			comments, _, err := client.Issues.ListIssueComments(ctx, owner, repo, issue.Index, gitea_sdk.ListIssueCommentOptions{})
			if err != nil {
				entry["found_in"] = "not checked: comments"
				return
			}
			for _, comment := range comments {
				if p := passage(comment.Body, parts); p != "" {
					entry["found_in"], entry["passage"] = fmt.Sprintf("comment %d", comment.ID), p
					entry["html_url"] = comment.HTMLURL
					return
				}
			}
		}()
	}
	wg.Wait()
}
