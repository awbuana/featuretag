package e2e

import (
	"os"
	"strings"
	"testing"
)

// requireFeature skips t unless feature is selected. An unset or "all"
// FEATURETAG_FEATURES runs everything, so `go test ./e2e` alone stays a full run.
func requireFeature(t *testing.T, feature string) {
	t.Helper()
	sel := os.Getenv("FEATURETAG_FEATURES")
	if sel == "" || sel == "all" {
		return
	}
	for _, f := range strings.Split(sel, ",") {
		if strings.TrimSpace(f) == feature {
			return
		}
	}
	t.Skipf("feature %q not selected (FEATURETAG_FEATURES=%s)", feature, sel)
}
