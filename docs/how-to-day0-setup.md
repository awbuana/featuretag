# How To: Day-0 Repository Setup & Bulk Annotation

This guide walks through onboarding an existing, unannotated Go backend onto `featuretag`—from discovering entry points (`grpc`, `http`, `worker`, `cron`) to tagging handlers via the setup wizard or headless CLI, gating test suites, and verifying with `featuretag lint`.

---

## Prerequisites

1. **Go 1.26.10+** and `featuretag` installed:
   ```bash
   go install github.com/awbuana/featuretag/cmd/featuretag@latest
   ```
2. *(Optional, for AI-assisted tag classification)* Either **Antigravity CLI (`agy`)** or **Claude Code (`claude`)** on your `PATH` and signed in.
   - `featuretag` auto-detects `agy` and `claude`. The wizard needs one of them to label handlers. A handler is an exported method whose first argument is `context.Context`.
   - Importantly, `agy` / `claude` run strictly in **read-only `--json-schema` mode**—`featuretag` itself mines real Jira tickets from Git and deterministically writes Go doc comments.

---

## Option A: Setup wizard (recommended)

Run `featuretag` in a terminal inside your module:

1. **Coding agent.** Pick Claude Code or Antigravity (`agy`). It labels your handlers, and only its files are installed.
2. **Folders.** Type patterns such as `handler/*/*`. The screen shows which folders match and how many handlers each holds.
3. **Install.** The agent's skill and rule are ticked. A required Jira ticket, `AGENTS.md` and lint hooks are opt-in.
4. **Services.** All are ticked. `a` selects all, `u` clears, `Space` picks one.
5. **Names.** Approve the proposed feature names; `+` adds one.
6. **Review.** Check each label and its diff (`e` edits, `d` takes a deeper look), then press `Enter` to apply.

If the agent isn't installed, the wizard still writes the settings and files, and labels nothing.

Running `featuretag` again goes straight to handlers that have no label yet. `featuretag init` repeats the full wizard.

---

## Option B: Incremental Rollout (One gRPC Service at a Time)

On large monoliths with dozens of gRPC services, you can onboard incrementally—either interactively or headlessly:

```bash
# Wizard pre-filtered to just BillingServer and UserServer
featuretag annotate --dir ./backend --service BillingServer,UserServer

# Headless dry-run preview (prints unified Go diffs without modifying files)
featuretag annotate --dir ./backend --service BillingServer --one-shot

# Headless apply (writes //featuretag: comments and updates the features list)
featuretag annotate --dir ./backend --service BillingServer --one-shot --apply
```

If you only enforce `lint` on the packages/services you've onboarded so far, scope `entry_pkgs` in `.featuretag.yml` accordingly and expand `entry_pkgs` as you annotate remaining packages.

---

## Option C: Headless Full-Repo Bootstrap

To bootstrap `.featuretag.yml`, a `features` list, handler annotations, and `SKILL.md` in one non-interactive command:

```bash
# Preview everything as JSON or unified diff first
featuretag init --dir ./backend --one-shot

# Apply to disk (add --agents-md if you also want AGENTS.md updated)
featuretag init --dir ./backend --one-shot --apply
```

---

## Step 4: Gate Your Test Suites by Feature Tag

Read `FEATURETAG_FEATURES` in a small test helper so running `go test ./e2e/...` locally with the env var unset still runs everything, while CI runs only the selected features:

```go
package e2e

import (
	"os"
	"strings"
	"testing"
)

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
```

Then at the top of each feature test:

```go
func TestBilling_CreateInvoice(t *testing.T) {
	requireFeature(t, "billing")
	// ...
}
```

---

## Step 5: Tag Cross-Cutting Helpers & Verify with `lint`

1. Shared infrastructure whose true blast radius is wider than its static call graph (e.g., DB transaction wrappers like `withTx`, auth interceptors, connection config) can carry the built-in `all` tag:
   ```go
   //featuretag:all // every write path runs through withTx
   func (d *DB) withTx(ctx context.Context, fn func(*sql.Tx) error) error {
   ```
   *(Tip: `featuretag blast` automatically highlights high-fanout helpers that reach many features/entry points!)*
2. Run `lint` to confirm every handler in `entry_pkgs` has valid tags and tickets:
   ```bash
   featuretag lint --dir ./backend
   ```
