package featuretag

import (
	"fmt"
	"go/ast"
	"go/token"
	"regexp"
	"strings"
)

// Directive starts a feature annotation in a doc comment. The syntax follows
// golangci-lint's //nolint: comma-separated tags with no spaces, and an
// optional explanation after a second "//". Jira keys in the explanation
// (PAY-123) are the tickets behind the entry point:
//
//	// PayInvoice handles /billing.v1.BillingService/PayInvoice.
//	//
//	//featuretag:billing,payment // PAY-123 PAY-140
//	func (s *BillingServer) PayInvoice(...)
//
//	//featuretag:all // every write path goes through here
//	func (d *DB) withTx(...)
//
// There is no space after "//", so Go treats the line as a directive: gofmt
// keeps it at the end of the doc comment and godoc hides it.
const Directive = "//featuretag:"

// AllFeatures is the built-in tag that selects every feature. Put it on
// shared code, such as a transaction helper, whose blast radius the call
// graph understates.
const AllFeatures = "all"

// tagRE is the tag syntax: lowercase, so the line stays a Go directive.
var tagRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// ticketRE matches a Jira issue key: project key, dash, number.
var ticketRE = regexp.MustCompile(`\b[A-Z][A-Z0-9_]+-[0-9]+\b`)

// Annotation is what a doc comment declares.
type Annotation struct {
	Tags    []string // feature tags, in order
	Tickets []string // Jira keys from the explanations, deduplicated, in order
}

// annotation is the result of parsing one doc comment.
type annotation struct {
	tags     []string
	tickets  []string
	pos      token.Pos     // first directive line
	problems []annoProblem // malformed lines; they contribute nothing
}

type annoProblem struct {
	pos token.Pos
	msg string
}

// ParseDirective returns the feature tags declared in a doc comment.
// Malformed annotations contribute no tags; Lint reports them.
func ParseDirective(doc *ast.CommentGroup) []string {
	return parseAnnotation(doc).tags
}

// ParseAnnotation returns the feature tags and Jira tickets declared in a doc
// comment. Malformed annotations contribute nothing; Lint reports them.
func ParseAnnotation(doc *ast.CommentGroup) Annotation {
	a := parseAnnotation(doc)
	return Annotation{Tags: a.tags, Tickets: a.tickets}
}

func parseAnnotation(doc *ast.CommentGroup) annotation {
	var a annotation
	if doc == nil {
		return a
	}
	for _, c := range doc.List {
		rest, ok := strings.CutPrefix(c.Text, Directive)
		if !ok {
			if spaced(c.Text) {
				a.problems = append(a.problems, annoProblem{c.Pos(),
					fmt.Sprintf("write %s without a space after // (%q is plain text to Go, not a directive)", Directive, c.Text)})
			}
			continue
		}
		tags, explanation, err := parseTags(rest)
		if err != "" {
			a.problems = append(a.problems, annoProblem{c.Pos(), fmt.Sprintf("%q: %s", c.Text, err)})
			continue
		}
		if a.pos == token.NoPos {
			a.pos = c.Pos()
		}
		a.tags = append(a.tags, tags...)
		for _, t := range ticketRE.FindAllString(explanation, -1) {
			if !contains(a.tickets, t) {
				a.tickets = append(a.tickets, t)
			}
		}
	}
	return a
}

// parseTags reads "billing,payment // optional explanation" and returns the
// tags, the explanation, and a problem description if the line is malformed.
func parseTags(s string) (tags []string, explanation, problem string) {
	spec := s
	if i := strings.IndexAny(s, " \t"); i >= 0 {
		spec, explanation = s[:i], strings.TrimSpace(s[i:])
	}
	if explanation != "" && !strings.HasPrefix(explanation, "//") {
		return nil, "", `tags are comma-separated without spaces; put an explanation after "//"`
	}
	if spec == "" {
		return nil, "", "no tags"
	}
	tags = strings.Split(spec, ",")
	for _, t := range tags {
		if !tagRE.MatchString(t) {
			return nil, "", fmt.Sprintf("invalid tag %q: use lowercase letters, digits, - and _", t)
		}
	}
	return tags, strings.TrimPrefix(explanation, "//"), ""
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// spaced reports a would-be annotation written as "// featuretag:...".
func spaced(text string) bool {
	body, ok := strings.CutPrefix(text, "//")
	if !ok || !strings.HasPrefix(body, " ") && !strings.HasPrefix(body, "\t") {
		return false
	}
	return strings.HasPrefix(strings.TrimLeft(body, " \t"), strings.TrimPrefix(Directive, "//"))
}
