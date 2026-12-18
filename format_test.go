package featuretag

import (
	"bytes"
	"strings"
	"testing"
)

func TestSelectionGrep(t *testing.T) {
	cases := []struct {
		name string
		sel  Selection
		want string
	}{
		{"none", Selection{}, ""},
		{"all", Selection{All: true, AllReasons: []string{"go.mod matches AllOn"}}, ".*"},
		{"one", Selection{Features: []string{"billing"}}, `@(?:billing)(?![\w-])`},
		{"many", Selection{Features: []string{"billing", "payment", "user_admin"}}, `@(?:billing|payment|user_admin)(?![\w-])`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.sel.Grep(); got != c.want {
				t.Errorf("Grep() = %q, want %q", got, c.want)
			}
		})
	}
}

func TestSelectionMarkdown(t *testing.T) {
	sel := Selection{
		Features: []string{"billing", "user"},
		Details: []Feature{
			{Name: "billing", Tickets: []string{"BILL-201"}, EntryPoints: []string{"(*grpc.BillingServer).CreateInvoice"}},
			{Name: "user", EntryPoints: []string{"(*grpc.UserServer).GetUser", "(*grpc.UserServer).List"}},
		},
		Traces: []Trace{{
			Func:   "(*store/pg.DB).GetUser",
			Reason: "changed at store/pg/user.go:14",
			Paths: []Path{
				{Features: []string{"billing"}, Tickets: []string{"BILL-201"}, Chain: []string{"(*grpc.BillingServer).CreateInvoice", "(*store/pg.DB).GetUser"}},
				{Features: []string{"user"}, Chain: []string{"(*grpc.UserServer).GetUser", "(*store/pg.DB).GetUser"}},
			},
		}},
	}
	var b bytes.Buffer
	sel.Markdown(&b)
	got := b.String()
	for _, want := range []string{
		"### featuretag: `billing,user`\n",
		"| Feature | Jira tickets | Entry points |\n",
		"| `billing` | BILL-201 | `(*grpc.BillingServer).CreateInvoice` |\n",
		"| `user` | — | `(*grpc.UserServer).GetUser`<br>`(*grpc.UserServer).List` |\n",
		"<details><summary>Why: 1 changed function</summary>\n",
		"- `(*store/pg.DB).GetUser` (changed at store/pg/user.go:14)\n",
		"  - `[billing]` (BILL-201) `(*grpc.BillingServer).CreateInvoice` → `(*store/pg.DB).GetUser`\n",
		"  - `[user]` `(*grpc.UserServer).GetUser` → `(*store/pg.DB).GetUser`\n",
		"</details>\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("Markdown() lacks %q; got:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Every feature is selected") {
		t.Errorf("Markdown() explains all although All is false:\n%s", got)
	}
}

func TestSelectionMarkdownAll(t *testing.T) {
	sel := Selection{
		All:        true,
		AllReasons: []string{"go.mod matches AllOn", "(*store/pg.DB).withTx is tagged all"},
	}
	var b bytes.Buffer
	sel.Markdown(&b)
	got := b.String()
	for _, want := range []string{
		"### featuretag: `all`\n",
		"**Every feature is selected because:**\n",
		"- go.mod matches AllOn\n",
		"- (*store/pg.DB).withTx is tagged all\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("Markdown() lacks %q; got:\n%s", want, got)
		}
	}
	if strings.Contains(got, "<details>") || strings.Contains(got, "| Feature |") {
		t.Errorf("Markdown() prints empty sections:\n%s", got)
	}
}

func TestSelectionMarkdownNone(t *testing.T) {
	var b bytes.Buffer
	(&Selection{}).Markdown(&b)
	if got := b.String(); !strings.HasPrefix(got, "### featuretag: no feature affected\n") {
		t.Errorf("Markdown() = %q", got)
	}
}

func TestMarkdownEscapesTableCells(t *testing.T) {
	sel := Selection{
		Features: []string{"billing"},
		Details:  []Feature{{Name: "billing", Tickets: []string{"A-1"}, EntryPoints: []string{"f|g"}}},
	}
	var b bytes.Buffer
	sel.Markdown(&b)
	if got := b.String(); !strings.Contains(got, "| `billing` | A-1 | `f\\|g` |\n") {
		t.Errorf("pipe not escaped:\n%s", got)
	}
}
