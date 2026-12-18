# featuretag

Find out which product features a Go change affects, even when the change sits deep in the store
layer.

Annotate your entry points (RPC handlers, consumers, cron jobs) with `//featuretag:<tags>`. You can
also name the Jira tickets behind each one. `featuretag` then does the following:

1. Maps a git diff to the Go functions it touches.
2. Walks the call graph backwards, through interface calls, until it reaches the annotated entry points.
3. Reports the affected features, with their entry points and Jira tickets.

The code in between (services, stores, helpers) needs no annotation.

Use the result to:

- **Test what matters.** Run only the suites for the affected features: e2e, integration, or any
  suite you can gate by tag.
- **Review with context.** Show reviewers and QA which features and tickets a change touches, for
  example in the CI job summary.
- **Trace requirements.** Link Jira tickets to the code that implements them, and use `lint` to
  require a ticket on every entry point.

```
store/pg.(*DB).GetUser changed
  [billing]      (BILL-201) grpc.(*BillingServer).CreateInvoice  → service.(*BillingService).Issue → store/pg.(*DB).GetUser
  [notification] (NOTIF-7)  worker.(*InvoicePaidConsumer).Handle → service.(*Notifier).InvoicePaid → store/pg.(*DB).GetUser
  [user]         (USER-11)  grpc.(*UserServer).GetUser           → service.(*UserService).Get    → store/pg.(*DB).GetUser
selected: billing,notification,user
```

## Install

Requires Go **1.26.10 or newer**. CI tests Go 1.26.10, the latest 1.26.x and the latest 1.27.x.

```bash
go install github.com/awbuana/featuretag/cmd/featuretag@latest   # CLI
go get github.com/awbuana/featuretag                             # library
```

## Annotate entry points

```go
// PayInvoice handles /billing.v1.BillingService/PayInvoice.
//
//featuretag:billing,payment // PAY-123
func (s *BillingServer) PayInvoice(ctx context.Context, req *PayInvoiceRequest) (*Empty, error) {

// withTx runs fn in a transaction.
//
//featuretag:all // every write path goes through here
func (d *DB) withTx(ctx context.Context, fn func(*sql.Tx) error) error {
```

The syntax follows golangci-lint's `//nolint:errcheck,gosec`:

```text
//featuretag:<tag>[,<tag>...][ // <explanation>]
```

- **Placement.** Put the directive in the function or method's doc comment (attached directly above
  `func`, with no blank line between them). Multiple `//featuretag:` lines on the same function are
  merged, with Jira tickets deduplicated in order.
- **No space after `//`.** Write `//featuretag:` without a space or tab after `//`. That makes the
  line a Go directive: `gofmt` keeps it at the end of the doc comment and `godoc` hides it.
- **Tag format.** One or more comma-separated tags with no spaces. Each tag must match
  `^[a-z0-9][a-z0-9_-]*$` — starting with a lowercase letter (`a-z`) or digit (`0-9`), followed by
  lowercase letters, digits, `-`, or `_`.
- **Explanation (optional).** Separated from the tags by whitespace (` ` or `\t`) followed by `//`.
- **Jira tickets (optional).** Jira keys in the explanation are extracted as the tickets behind the
  entry point: `//featuretag:billing,payment // PAY-123 refunds later in PAY-140`. A key matches
  `\b[A-Z][A-Z0-9_]+-[0-9]+\b` (starts with an uppercase letter, at least 2 characters in the project
  key using `A-Z`, `0-9`, or `_`, then `-`, then digits). `select --format json` lists the tickets
  for each affected feature, and `jira.require_ticket` makes `lint` require a ticket on every entry
  point.
- **`//featuretag:all`** is built in and optional. Use it on shared code whose real blast radius is
  wider than its call graph, such as a transaction helper or connection settings. Any change that
  reaches it selects every suite. It is always allowed, even when `features_file` is set.
- **Malformed annotations are errors.** Invalid directives contribute no tags or tickets and fail
  both `lint` and `select`, so a typo can't quietly drop an entry point.
- **Any valid tag works by default.** To catch typos, list the allowed tags in a file (one tag per
  line; blank lines and `#` comments are ignored) and set `features_file`. Then any other tag is an
  error.

#### Accepted vs. rejected examples

| Annotation | Valid? | Notes |
|---|---|---|
| `//featuretag:billing` | Yes | Single tag |
| `//featuretag:billing,payment` | Yes | Multiple comma-separated tags (no spaces) |
| `//featuretag:v2-api,user_admin` | Yes | Lowercase letters, digits, `-`, and `_` (starts with `a-z` or `0-9`) |
| `//featuretag:billing // BILL-201` | Yes | Tag with explanation and Jira ticket (`BILL-201`) |
| `//featuretag:billing,payment // PAY-123, A2B_X-9` | Yes | Multiple tickets extracted and deduplicated in order |
| `//featuretag:all // shared tx helper` | Yes | Built-in `all` tag with explanation |
| `// featuretag:billing` | No | Space or tab after `//` makes it plain text, not a Go directive |
| `//featuretag:billing, payment` | No | Space between tags |
| `//featuretag:Billing` | No | Uppercase letters are not allowed in tags |
| `//featuretag:-billing` | No | Tags must start with `a-z` or `0-9` |
| `//featuretag:billing,,payment` | No | Empty tag between commas |
| `//featuretag:` | No | At least one tag is required |
| `//featuretag:billing PAY-123` | No | Explanation must start with `//` |

## CLI

```bash
# Open the interactive TUI (Setup / Init, Service Annotator, Blast-Radius Explorer)
featuretag --dir ./backend

# Features touched by this branch (stdout: "billing,payment", "all" or empty)
featuretag select --dir ./backend --base origin/main --explain

# The same, with the entry points and Jira tickets behind each feature
featuretag select --dir ./backend --base origin/main --format json

# Uncommitted changes only
featuretag select --dir ./backend --base HEAD --worktree

# Full blast radius of a diff, symbol, or struct/RPC field (includes unannotated callers & omitting struct literals)
featuretag blast --dir ./backend --worktree --base HEAD
featuretag blast --dir ./backend "DB.GetUser" --format json
featuretag blast --dir ./backend "CreateInvoiceRequest.AmountCents" --format json

# Auto-annotate specific gRPC services or an entire repo headlessly via agy or claude
featuretag annotate --dir ./backend --service BillingServer --one-shot --apply
featuretag init     --dir ./backend --one-shot --apply

# Install the featuretag SKILL.md (prompts for permission before touching AGENTS.md; or pass --agents-md)
featuretag skill install --dir ./backend --with-rule --with-hook

# Fail when an entry point has no annotation (or no ticket, with jira.require_ticket), or a tag is unknown
featuretag lint --dir ./backend
```

`--format json` output (`all_reasons` explains *why* `"all": true` was triggered — e.g., a `go.mod` change matching `all_on`, a `//featuretag:all` helper reached, or an unmapped function triggering `--fail-open`; it is `[]` when `"all": false`):

```json
{
  "selected": "billing,payment",
  "all": false,
  "all_reasons": [],
  "features": ["billing", "payment"],
  "details": [
    {"feature": "billing", "tickets": ["PAY-123", "PAY-140"], "entry_points": ["(*grpc.BillingServer).PayInvoice"]},
    {"feature": "payment", "tickets": ["PAY-123", "PAY-140"], "entry_points": ["(*grpc.BillingServer).PayInvoice"]}
  ]
}
```

## TUI Wizard & Agentic Annotation (`agy` / `claude`)

Don't want to tag dozens of controllers by hand or guess a change's blast radius? Run `featuretag` (or
`featuretag tui`, `featuretag init`, `featuretag annotate`, `featuretag blast --tui`) in a terminal:

1. **Service & Handler Selector (`1 Annotate`).** Groups candidate entry points by
   `Package -> Service Struct -> Methods` (e.g., `grpc.BillingServer`, `worker.InvoicePaidConsumer`).
   - Filter with `/`, toggle individual services or methods with `Space`, press `a` to **Select All** or
     `u` to **Unselect All**, and press `t` to include already-annotated handlers.
   - Switch between **Guided (2-Step: approve feature catalog first, then classify)** and **One-Shot
     (single AI pass)** with `m`.
2. **Read-only AI + Deterministic Go Patcher.** `featuretag` auto-detects `agy` (Antigravity CLI) or
   `claude` (Claude Code) on `PATH` (overridable via `--agent agy|claude|none`), feeds pre-computed SSA
   downstream call dossiers in read-only `--json-schema` mode, mines real Jira keys from Git branch/line
   history (never AI-invented), previews minimal AST doc-comment diffs, and lets you press `d` for a
   deeper tool-assisted pass on ambiguous handlers before writing files. When no AI CLI is installed,
   the TUI still runs in offline `static-only` mode.
3. **Blast-Radius Explorer (`2 Blast Radius`).** Inspect either your Git diff or any symbol/package
   (`/` fuzzy search). Highlights reached features, **unannotated root callers** (press `a` to jump
   straight to annotating them), and high-fanout helpers (press `A` to tag with `//featuretag:all`).

## Coding Agent Skills (`SKILL.md` & `AGENTS.md`)

Keep annotations and `features.txt` updated automatically while your coding agent writes new handlers,
adjusts mandatory RPC/DTO fields shared across processes, or modifies `store` / `service` layers:

```bash
# Install .agents/skills/featuretag/SKILL.md and .claude/skills/featuretag/SKILL.md
# (In an interactive terminal, prompts for permission before adding rules to AGENTS.md)
featuretag skill install --dir ./backend

# Non-interactive opt-in to also update AGENTS.md, workspace rules, and Stop / pre-commit lint hooks
featuretag skill install --dir ./backend --agents-md --with-rule --with-hook

# Or install directly from GitHub via the skills CLI
npx skills add awbuana/featuretag
```

When active, the agent uses:
- `featuretag blast "<Struct>.<Field>" --format json` (plus cross-process `.proto` / JSON / event wire checks)
  whenever a mandatory or contract field `X` on RPC `Y` is adjusted—catching direct readers, protobuf
  getters (`Get<X>()`), and composite literals `Struct{...}` across processes `A`, `B`, `C` that omit `X`.
- `featuretag blast --worktree --format json` and `featuretag annotate --format json` (instant static
  dossier & git-mined tickets, no nested AI call), followed by `featuretag lint` to verify every change.

## Configuration

Put a `.featuretag.yml` in the module root. Command-line flags override it, and anything it
leaves out keeps its default.

```yaml
# Exported methods in these packages are entry points and must carry //featuretag:.
entry_pkgs:
  - grpc/...            # grpc and every package below it
  - worker              # exactly worker
  - internal/*/handler  # globs match one path segment

# Entry points in entry_pkgs must name a Jira ticket: //featuretag:billing // BILL-201
jira:
  require_ticket: true

# Changed paths that select every feature.
all_on: [go.mod, go.sum, store/pg/migrations/]

# Only these tags are allowed (one per line). Leave it out to allow any tag.
features_file: features.txt

# ignore: [docs/]
# algo: vta              # or cha
# fail_open: true
```

Unknown keys are errors, so a typo can't silently turn a check off. Use `--config` to read
another file. In Go, `featuretag.LoadOptions(dir, "")` gives you the same merged `Options`.

`entry_pkgs` patterns are relative to the module path:

| Pattern | Matches |
|---|---|
| `grpc` | Only the `grpc` package |
| `grpc/...` | `grpc` and everything below it |
| `internal/*/handler` | `internal/billing/handler`, `internal/user/handler`, … |
| `internal/*/...` | Everything below any `internal/<x>/` |
| `...` | Every package |

| Flag | Default | Meaning |
|---|---|---|
| `--dir` | `.` | Go module to analyze. The flags below take paths relative to it. |
| `--config` | `.featuretag.yml` | Config file in `--dir`. If it's missing, the defaults apply. |
| `--entry-pkgs` | | Packages whose exported methods must be annotated (`lint`). |
| `--require-ticket` | `false` | `lint`: entry points in `--entry-pkgs` must name a Jira ticket. |
| `--format` | `text` | `select` output: `text`, or `json` with entry points and tickets per feature. |
| `--base` / `--head` | `origin/main` / `HEAD` | Compare `base...head`, from the merge base. |
| `--all-on` | `go.mod,go.sum,*.proto` | Changed paths that select every feature: a `dir/` prefix, a path or a glob. |
| `--ignore` | | Changed paths that select nothing. |
| `--algo` | `vta` | `vta` follows which types flow into each interface. `cha` links every implementation: more edges, never fewer. |
| `--fail-open` | `true` | Select `all` when a changed function reaches no annotated entry point. |
| `--features` | | File of allowed tags. If it's unset, any tag is allowed. |

## Library

```go
opts, err := featuretag.LoadOptions("./backend", "") // defaults + ./backend/.featuretag.yml
if err != nil { ... }

diff, err := featuretag.GitDiff(opts.Dir, "origin/main", "HEAD")
if err != nil { ... }
sel, err := featuretag.Select(opts, diff)
if err != nil { ... }

sel.Explain(os.Stderr)
fmt.Println(sel.All, sel.Features) // false [billing payment]
for _, f := range sel.Details {
	fmt.Println(f.Name, f.Tickets) // billing [PAY-123 PAY-140]
}

report, err := featuretag.Lint(opts) // checks opts.EntryPkgs; report.Problems lists missing/unknown tags
```

`Select` accepts any `*Diff`, so you can feed it from `ParseDiff` (raw `git diff --unified=0`
output) or build one yourself. `ParseAnnotation` exposes the annotation parser (tags and tickets).

## How a diff becomes features

1. **Lines to seeds.**
   - A changed function is a seed.
   - A changed type, var or const makes every function that uses it a seed. For a struct or
     interface, that includes uses of its fields and methods.
2. **Call graph.** `golang.org/x/tools` SSA plus VTA (or CHA). The program's wiring (`main`)
   tells VTA which store implementation sits behind each interface.
3. **Reverse walk.** A breadth-first search over callers stops at every annotated function. A
   closure counts as part of the function that creates it. So a closure passed to `withTx` maps to
   its creator, not to every caller of `withTx`.

### Rules that select everything

The walk selects every feature (`all`) in these cases:

- A changed path matches `--all-on`.
- A changed function reaches no annotated entry point (with `--fail-open`). Code that only `main`
  uses is the exception.
- The change reaches a `//featuretag:all` function.

### Limitations

- **Reflection and dynamic registration.** Static analysis can't see code reached through
  reflection or handlers registered dynamically. Keep a nightly full run.
- **Async hops.** The walk can't follow a message across a broker, so every consumer needs its own
  annotation. `lint` enforces this for `entry_pkgs`.
- **Untracked files.** `--worktree` doesn't include untracked files. Commit or `git add -N` them
  first.

## How-To Guides

Detailed step-by-step operational guides live under [`docs/`](docs/README.md):

- **[Day-0 Repository Setup & Bulk Annotation](docs/how-to-day0-setup.md)** — Interactive TUI wizard, service-by-service incremental rollout (`--service`), headless `--one-shot --apply`, and `FEATURETAG_FEATURES` test gating.
- **[Inspect Blast Radius & Mandatory Field Changes](docs/how-to-blast-radius.md)** — Querying branch/worktree diffs, functions, and struct fields (`featuretag blast "CreateInvoiceRequest.TaxID"`) shared across processes, plus acting on unannotated callers and high-fanout helpers.
- **[Automate Annotations with Coding Agents](docs/how-to-coding-agents.md)** — Installing `SKILL.md`, permission-gated `AGENTS.md` updates, and `Stop` / `pre-commit` lint hooks for `agy` and Claude Code.
- **[CI Selective Testing & Jira Traceability](docs/how-to-ci-and-jira.md)** — GitHub Actions workflow, PR blast-radius & `all_reasons` summaries, Jira enforcement, and troubleshooting.

## Example

[`example/`](example) is a small backend with the layout `grpc/ service/ store/ store/pg/ worker/`.
It has feature-gated e2e suites, and [`.github/workflows/ci.yml`](.github/workflows/ci.yml) wires
it to `featuretag` the way your own repository would. `go test ./...` at the root runs `Select` and
`Lint` against it.

## License

[MIT](LICENSE)
