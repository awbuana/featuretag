# How To: Day-0 Repository Setup & Bulk Annotation

This guide walks through onboarding an existing, unannotated Go backend onto `featuretag`—from discovering entry points (`grpc`, `http`, `worker`, `cron`) to tagging handlers via the interactive TUI or headless CLI, gating test suites, and verifying with `featuretag lint`.

---

## Prerequisites

1. **Go 1.26.10+** and `featuretag` installed:
   ```bash
   go install github.com/awbuana/featuretag/cmd/featuretag@latest
   ```
2. *(Optional, for AI-assisted tag classification)* Either **Antigravity CLI (`agy`)** or **Claude Code (`claude`)** on your `PATH` and signed in.
   - `featuretag` auto-detects `agy` and `claude`. If neither is installed, the TUI still works in offline **`static-only`** mode using package/receiver heuristics and Git history.
   - Importantly, `agy` / `claude` run strictly in **read-only `--json-schema` mode**—`featuretag` itself mines real Jira tickets from Git and deterministically writes Go doc comments.

---

## Option A: Interactive TUI Wizard (Recommended)

From the root of your repository (or passing `--dir ./backend`):

```bash
featuretag init --dir ./backend
# Or simply run `featuretag --dir ./backend` in any terminal
```

### Step 1: Configure `.featuretag.yml` & Agent Skills (`3 Setup / Init` tab)

1. **Choose `entry_pkgs`:** `featuretag` automatically highlights candidate boundary packages (such as `grpc`, `worker`, `internal/*/handler`).
   - Use `↑`/`↓` and `Space` to toggle packages, `a` to **Select All**, `u` to **Unselect All**, or `+` to add a custom pattern (for example, `internal/*/consumer`).
2. **Choose Validation Policy:**
   - **`jira.require_ticket: true`** — Require at least one Jira issue key (e.g., `//featuretag:billing // BILL-201`) on every entry point in `entry_pkgs`.
   - **`features_file: features.txt`** — Keep an explicit allowlist of valid feature tags so typos like `paymnet` fail fast.
3. **Choose Coding Agent Automation:**
   - **`Install Agent Skill (SKILL.md)`** — Writes `.agents/skills/featuretag/SKILL.md` and `.claude/skills/featuretag/SKILL.md`.
   - **`Install Workspace Rule`** — Writes `.agents/rules/featuretag.md` and an idempotent section in `CLAUDE.md`.
   - **`Allow editing AGENTS.md`** — Opt-in checkbox to add idempotent annotation & RPC field blast-radius guidelines to your root `AGENTS.md`.
   - **`Install Stop & Pre-Commit Lint Hook`** — Runs sub-second `featuretag lint` before coding agents finish a turn or Git commits land.
4. Press **`Enter`** to save `.featuretag.yml` and jump straight into **`1 Annotate`**.

### Step 2: Select Services & Classification Mode (`1 Annotate` tab)

In the Service & Entry Point tree:

- **Scope to specific services or everything:**
  - Press `a` (**Select All**) or `u` (**Unselect All**).
  - Highlight a service (e.g., `grpc.BillingServer`) and press `Space` to toggle the entire service, or press `→` to expand individual RPC methods and toggle them one by one.
  - Press `/` to fuzzy-filter by service, package, or method name.
- **Choose Guided vs. One-Shot (`m` key):**
  - **Guided (2-Step: Catalog → Tag)** *(recommended for Day 0)*: First infers a coarse product feature catalog (e.g., `user`, `billing`, `payment`, `notification`) from your tests, `.proto` files, and handlers. You review/add/remove tags in Step 1 before handlers are classified against that exact catalog—preventing tag sprawl.
  - **One-Shot (Single AI Pass)**: Classifies all selected handlers in a single pass straight to the diff review table.
- Press **`Enter`** to run classification.

### Step 3: Review AST Diffs, Edit Inline & Apply

In the split-pane **Review Proposals** view:

- **Left pane** shows each handler, its proposed tags (`[NEW]` if not yet in `features.txt`), and Jira tickets mined from `git log -L`, branch names, and doc comments (`[NO TICKET]` if `require_ticket` is enabled and no ticket was found in Git history).
- **Right pane** shows the AI rationale, downstream SSA call-graph callees, and the exact Go unified diff preview.
- Useful keys before saving:
  - `e` — **Inline edit** tags (`billing,payment`) and Jira keys (`PAY-123`).
  - `d` — **Deep Inspect** an ambiguous handler (runs a targeted read-only agent pass with repo file/grep tools).
  - `Space` — Accept or skip individual proposals (`a` all / `u` none).
- Press **`Enter`** to apply all accepted annotations, update `features.txt`, and run `featuretag lint`.

---

## Option B: Incremental Rollout (One gRPC Service at a Time)

On large monoliths with dozens of gRPC services, you can onboard incrementally—either interactively or headlessly:

```bash
# Interactive TUI pre-filtered to just BillingServer and UserServer
featuretag annotate --dir ./backend --service BillingServer,UserServer

# Headless dry-run preview (prints unified Go diffs without modifying files)
featuretag annotate --dir ./backend --service BillingServer --one-shot

# Headless apply (writes //featuretag: comments and updates features.txt)
featuretag annotate --dir ./backend --service BillingServer --one-shot --apply
```

If you only enforce `lint` on the packages/services you've onboarded so far, scope `entry_pkgs` in `.featuretag.yml` accordingly and expand `entry_pkgs` as you annotate remaining packages.

---

## Option C: Headless Full-Repo Bootstrap

To bootstrap `.featuretag.yml`, `features.txt`, handler annotations, and `SKILL.md` in one non-interactive command:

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
2. Run `lint` to confirm every exported method in `entry_pkgs` has valid tags and tickets:
   ```bash
   featuretag lint --dir ./backend
   ```
