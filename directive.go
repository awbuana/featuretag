package testscope

import (
	"go/ast"
	"go/token"
	"strings"
)

// DirectivePrefix marks a function as a feature entry point. There is no
// space after "//", so gofmt treats the line as a directive: it keeps it at
// the end of the doc comment and godoc hides it.
const DirectivePrefix = "//ci:feature"

// AllFeatures is the built-in tag that selects every feature. Put it on
// shared code, such as a transaction helper, whose blast radius the call
// graph understates.
const AllFeatures = "all"

// ParseDirective returns the feature tags declared in a doc comment. Tags may
// be separated by spaces or commas, and a comment may hold several directive
// lines.
func ParseDirective(doc *ast.CommentGroup) []string {
	feats, _ := parseDirective(doc)
	return feats
}

func parseDirective(doc *ast.CommentGroup) ([]string, token.Pos) {
	if doc == nil {
		return nil, token.NoPos
	}
	var feats []string
	pos := token.NoPos
	for _, c := range doc.List {
		rest, ok := strings.CutPrefix(c.Text, DirectivePrefix)
		if !ok || (rest != "" && rest[0] != ' ' && rest[0] != '\t') {
			continue // not ours, e.g. //ci:featureflag
		}
		if pos == token.NoPos {
			pos = c.Pos()
		}
		feats = append(feats, strings.FieldsFunc(rest, func(r rune) bool {
			return r == ' ' || r == '\t' || r == ','
		})...)
	}
	return feats, pos
}
