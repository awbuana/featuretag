package agent

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/awbuana/featuretag"
)

func TestUnwrapStructuredJSONVariants(t *testing.T) {
	type outShape struct {
		Features []ProposedFeature `json:"features"`
	}

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			"direct object",
			`{"features":[{"tag":"billing","description":"Invoices"}]}`,
			"billing",
		},
		{
			"claude structured_output envelope",
			`{"type":"result","subtype":"success","structured_output":{"features":[{"tag":"payment","description":"Payments"}]}}`,
			"payment",
		},
		{
			"fenced markdown inside result string",
			"{\"result\":\"Here you go:\\n```json\\n{\\\"features\\\":[{\\\"tag\\\":\\\"notification\\\",\\\"description\\\":\\\"Emails\\\"}]}\\n```\"}",
			"notification",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got outShape
			if err := unwrapStructuredJSON([]byte(c.raw), &got); err != nil {
				t.Fatalf("unwrap error: %v", err)
			}
			if len(got.Features) != 1 || got.Features[0].Tag != c.want {
				t.Fatalf("got %+v, want tag %q", got, c.want)
			}
		})
	}
}

func TestNormalizeTag(t *testing.T) {
	if got := NormalizeTag("Billing / V2"); got != "billing---v2" && !strings.HasPrefix(got, "billing") {
		t.Errorf("NormalizeTag = %q", got)
	}
	if got := NormalizeTag("user_admin"); got != "user_admin" {
		t.Errorf("NormalizeTag = %q, want user_admin", got)
	}
	if got := NormalizeTag("---"); got != "" {
		t.Errorf("NormalizeTag(---) = %q, want empty", got)
	}
}

func TestMockAgyAndClaudeRunners(t *testing.T) {
	binDir := t.TempDir()

	// Mock agy script: verifies -p is passed with non-flag prompt argument, returns JSON envelope.
	agyScript := `#!/bin/sh
last=""
for arg in "$@"; do
  last="$arg"
done
case "$last" in
  -*)
    echo "expected prompt string after -p, got flag $last" >&2
    exit 2
    ;;
esac
echo '{"structured_output":{"proposals":[{"func_name":"(*grpc.BillingServer).PayInvoice","tags":["Billing","payment","new_domain"],"confidence":"high","rationale":"Calls Pay and publishes invoice.paid"}]}}'
`
	agyBin := filepath.Join(binDir, "mock-agy")
	if err := os.WriteFile(agyBin, []byte(agyScript), 0o755); err != nil {
		t.Fatal(err)
	}

	// Mock claude script: reads prompt from stdin and returns Claude envelope.
	claudeScript := `#!/bin/sh
prompt="$(cat)"
if [ -z "$prompt" ]; then
  echo "expected non-empty stdin prompt" >&2
  exit 2
fi
echo '{"type":"result","structured_output":{"features":[{"tag":"billing","description":"Invoicing"},{"tag":"payment","description":"Checkout"}]}}'
`
	claudeBin := filepath.Join(binDir, "mock-claude")
	if err := os.WriteFile(claudeBin, []byte(claudeScript), 0o755); err != nil {
		t.Fatal(err)
	}

	dossiers := []featuretag.MethodDossier{
		{
			EntryMethod: featuretag.EntryMethod{
				FuncName:  "(*grpc.BillingServer).PayInvoice",
				ServiceID: "grpc.BillingServer",
				Receiver:  "BillingServer",
				Method:    "PayInvoice",
				File:      "grpc/billing.go",
				FuncLine:  44,
			},
			MinedTickets: []string{"PAY-123"},
		},
	}

	// 1. Test mock agy classification (strict catalog: new_domain filtered out when allowNewTags=false)
	agyRunner := &Runner{Kind: KindAgy, Binary: agyBin, Dir: binDir}
	var progressCalls int
	props, err := agyRunner.ClassifyDossiers(context.Background(), []string{"billing", "payment"}, false, dossiers, func(done, total int, svc string) {
		progressCalls++
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(props) != 1 || !reflect.DeepEqual(props[0].Tags, []string{"billing", "payment"}) || !reflect.DeepEqual(props[0].Tickets, []string{"PAY-123"}) {
		t.Fatalf("unexpected agy proposal: %+v", props)
	}
	if progressCalls < 2 {
		t.Errorf("expected start+finish progress callbacks, got %d", progressCalls)
	}

	// With allowNewTags=true, new_domain is kept and flagged in NewTags!
	propsNew, err := agyRunner.ClassifyDossiers(context.Background(), []string{"billing", "payment"}, true, dossiers, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(propsNew[0].NewTags, []string{"new_domain"}) {
		t.Fatalf("expected NewTags=[new_domain], got %+v", propsNew[0])
	}

	// 2. Test mock claude catalog discovery
	claudeRunner := &Runner{Kind: KindClaude, Binary: claudeBin, Dir: binDir}
	cat, err := claudeRunner.ProposeCatalog(context.Background(), &featuretag.Discovery{}, dossiers)
	if err != nil {
		t.Fatal(err)
	}
	if len(cat) != 2 || cat[0].Tag != "billing" || cat[1].Tag != "payment" {
		t.Fatalf("unexpected claude catalog: %+v", cat)
	}
}
