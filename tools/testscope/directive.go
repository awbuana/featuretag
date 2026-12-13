package main

import (
	"go/ast"
	"go/token"
	"strings"
)

// directivePrefix marks a function as a feature entry point:
//
//	// CreateInvoice handles /billing.v1.BillingService/CreateInvoice.
//	//
//	//ci:feature billing
//	//ci:feature payment
//	func (s *BillingServer) CreateInvoice(...)
//
// There is no space after "//", so gofmt treats it as a directive: it keeps
// the line at the end of the doc comment and godoc hides it.
const directivePrefix = "//ci:feature"

// allFeatures is the built-in tag that selects every feature, for shared code
// such as a transaction helper.
const allFeatures = "all"

// parseFeatures returns the feature tags in a doc comment and the position of
// the first directive. Tags may be space- or comma-separated, and a doc comment
// may hold several directives.
func parseFeatures(doc *ast.CommentGroup) ([]string, token.Pos) {
	if doc == nil {
		return nil, token.NoPos
	}
	var feats []string
	pos := token.NoPos
	for _, c := range doc.List {
		rest, ok := strings.CutPrefix(c.Text, directivePrefix)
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
