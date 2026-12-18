---
name: featuretag
description: >-
  Maintain //featuretag: Go entry-point annotations, inspect change blast radius
  across RPCs, struct/proto fields, background processes, services, and stores,
  link Jira tickets, and run selective feature tests. Use whenever adding,
  renaming, or editing Go RPC/HTTP handlers, message consumers, cron jobs,
  request/DTO/proto fields (such as making a field mandatory or changing its
  semantics), or shared service/store code in a repository using featuretag.
---

# `featuretag` Workflow for Coding Agents

`featuretag` maps Go changes to product features by walking the SSA + VTA call
graph backwards from changed functions, types, struct fields, and constants to
entry points annotated with `//featuretag:<tags>[ // <JIRA-KEY>]`. Intermediate
`service` and `store` layers need **no** annotation unless their blast radius
spans every feature (`//featuretag:all`).

## Core Operating Principle: Annotate Directly, Query via CLI

1. **Write `//featuretag:` annotations yourself:** Because you are already the
   coding agent editing the Go code, **add or update `//featuretag:` doc-comment
   directives directly with your file-editing tools** whenever you create or
   touch an entry point (or discover an unannotated one in your blast radius).
   Never ask the user to annotate controllers manually, and **never launch the
   interactive TUI (`featuretag` / `featuretag tui`)** from an agent shell.
2. **Use the `featuretag` CLI for deterministic static analysis & validation:**
   Call the non-interactive CLI flags (`featuretag blast --format json`,
   `featuretag annotate --format json`, `featuretag select`, `featuretag lint`)
   whenever you need call-graph blast radius, static handler dossiers, git-mined
   Jira tickets, or lint verification. Avoid `--one-shot` (which spawns a nested
   AI CLI) unless the user explicitly asks for bulk automated onboarding.
   - If `featuretag` is not on `PATH` (`command -v featuretag` finds nothing),
     **stop and ask the user to install it** instead of installing or running
     it yourself (no `go install` / `go run ...@latest` from the agent shell:
     that fetches and executes remote code the user has not approved). Give
     them the command to run:

     ```bash
     go install github.com/awbuana/featuretag/cmd/featuretag@latest
     ```

     and remind them that `$(go env GOPATH)/bin` must be on `PATH`. Continue
     with the CLI steps once they confirm it is installed; you can still write
     the `//featuretag:` annotations meanwhile.

---

## 1. Modifying RPC / Event / DTO Fields (e.g. Adjusting Mandatory Field `X` on RPC `Y`)

When you make a field `X` mandatory, tighten its validation, rename it, or
change its semantics on an RPC request/response, event payload, or shared struct
`T`, other processes (`A`, `B`, `C` — workers, consumers, cron jobs, or internal
callers) may also read, construct, or serialize `T.X`:

### Step 1: Run Field-Level Static Blast Radius

```bash
# Traces every direct read/write of T.X, protobuf getters (GetX()), AND
# composite literals T{...} that OMIT field X across all in-module processes!
featuretag blast "CreateInvoiceRequest.TaxID" --format json
```

- Check `traces` for `constructs <T> omitting field <X>`: any internal caller,
  cron job, or worker building `T{...}` without `X` will break once `X` becomes
  mandatory—update or flag every omitting caller.
- Check `features`, `details`, and `unannotated_entry_points` to see every RPC,
  worker, and consumer process (`A`, `B`, `C`) reached in the Go call graph.

### Step 2: Check Cross-Process & Wire-Contract Boundaries

Static Go SSA cannot cross message brokers or separate `go.mod` binaries.
Whenever `Field X` crosses a wire boundary (gRPC/Protobuf, HTTP JSON, Kafka /
PubSub / NATS event payload, or shared DB column):

1. Search the workspace for `.proto` field definitions/validation rules,
   generated getters (`Get<FieldX>()`), and wire keys (`json:"field_x"`,
   `db:"field_x"`) across all `cmd/*` binaries and sibling services/processes.
2. Verify every producer populates `Field X` and every consumer (`A`, `B`, `C`)
   handles the updated constraint or rollout transition safely.
3. Summarize the full blast radius (RPC `Y` + downstream processes `A`, `B`, `C`
   + affected features & Jira tickets) for the user.

---

## 2. Modifying Shared `store` / `service` Code

Check the blast radius of your working-tree or branch changes—including any
**unannotated** controllers your change reaches:

```bash
# Blast radius of current uncommitted changes vs HEAD
featuretag blast --worktree --base HEAD --format json

# Blast radius of a specific function, type, file, or package before editing
featuretag blast "DB.GetUser" --format json
```

1. **Inspect `features` and `details`:** Run only the affected feature
   tests, tagged `@<feature>` in Playwright:
   `npx playwright test --grep "$(featuretag select --base HEAD --worktree --format grep)"`,
   or the full suite when `"all": true`. An empty grep pattern means no test needs to run.
2. **Fix `unannotated_entry_points`:** If your change reaches any unannotated
   handlers or consumers, annotate them (Section 3) so selective testing does
   not fall back to fail-open `all`.
3. **Evaluate `high_fanout_candidates`:** If you created or modified a
   cross-cutting infrastructure helper (transaction wrapper, auth middleware,
   DB pool config) whose real blast radius covers every feature, annotate that
   helper directly with `//featuretag:all // <short reason>`.

---

## 3. Adding or Updating Entry Points (RPC / HTTP / Workers / Cron)

Whenever you add or modify a handler (an exported method whose first argument is
`context.Context`) in `entry_pkgs` (check
`.featuretag.yml`), add or update its `//featuretag:` directive in the method's
doc comment.

### Exact Directive Format

```go
// PayInvoice handles /billing.v1.BillingService/PayInvoice.
//
//featuretag:billing,payment // PAY-123
func (s *BillingServer) PayInvoice(ctx context.Context, req *PayInvoiceRequest) (*Empty, error) {
```

- **No space after `//`:** Must start with `//featuretag:` (never
  `// featuretag:`). Attach directly in the `func` doc comment with no blank
  line before `func`.
- **Tags (`^[a-z0-9][a-z0-9_-]*$`):** Comma-separated with **no spaces**
  (`billing,payment`), lowercase letters, digits, `-`, and `_`, starting with
  `a-z` or `0-9`.
- **Check allowed tags first:** If `.featuretag.yml` has a `features:` list,
  reuse its tags whenever they fit. Only add a tag to the list when introducing a
  genuinely new product feature.
- **Audit existing tags on modified handlers:** `featuretag lint` only checks
  that an annotation exists and uses valid tag names—it will not warn when a
  handler already tagged (e.g. `//featuretag:commission,refund`) is modified or
  calls a service belonging to another feature in `.featuretag.yml` (e.g.
  `disbursement`). Always review the handler's current tags against the
  services/domains it calls and add any missing tags.
- **Jira tickets (`\b[A-Z][A-Z0-9_]+-[0-9]+\b`):** Put real Jira keys after a
  second `//` (`//featuretag:billing // BILL-201`). Extract tickets from the
  user's prompt, current Git branch (`git rev-parse --abbrev-ref HEAD`), or
  recent commits. **Never invent or guess fake ticket numbers**—if
  `jira.require_ticket: true` is set and no real ticket key exists in context,
  ask the user for the Jira key.

### Validation Commands

```bash
# List discovered services, handlers, existing tags, and downstream call context
featuretag annotate --format json

# Verify all entry_pkgs annotations, allowed tags, and required Jira tickets
featuretag lint
```

Always finish your turn with `featuretag lint` exiting `0`.

---

## 4. Onboarding & Persisting Rules in `AGENTS.md`

- If `.featuretag.yml` does not exist yet, run `featuretag annotate --format json`
  to inspect candidate `entry_pkgs`, grouped services, and feature signals, then
  configure `.featuretag.yml` (with its `features:` list) and verify with `featuretag lint`.
- If the repository does not yet mention `featuretag` in `AGENTS.md`, **ask the
  user for permission** before editing `AGENTS.md` (then run
  `featuretag skill install --agents-md` to add the idempotent `featuretag`
  blast-radius and annotation section without disturbing existing content).
