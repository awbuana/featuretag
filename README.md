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

- **No space after `//`.** That makes the line a Go directive: gofmt keeps it at the end of the doc
  comment and godoc hides it.
- **Tags.** Comma-separated with no spaces, using lowercase letters, digits, `-` and `_`.
- **Explanation.** Optional; put it after a second `//`.
- **Jira tickets.** Jira keys in the explanation are the tickets behind the entry point:
  `//featuretag:billing,payment // PAY-123 refunds later in PAY-140`. A key is uppercase, then a
  dash, then a number. `select --format json` lists the tickets for each affected feature.
  `jira.require_ticket` makes `lint` require a ticket on every entry point.
- **`//featuretag:all`** is optional. Use it on shared code whose real blast radius is wider than
  its call graph, such as a transaction helper or connection settings. Any change that reaches it
  selects every suite.
- **Malformed annotations are errors.** `// featuretag:billing` (with a space), `Billing` or
  `billing, payment` fail `lint` and `select`. A typo can't quietly drop an entry point.
- **Any tag works by default.** To catch typos, list the allowed tags in a file and set
  `features_file`. Then any other tag is an error.

## CLI

```bash
# Features touched by this branch (stdout: "billing,payment", "all" or empty)
featuretag select --dir ./backend --base origin/main --explain

# The same, with the entry points and Jira tickets behind each feature
featuretag select --dir ./backend --base origin/main --format json

# Uncommitted changes only
featuretag select --dir ./backend --base HEAD --worktree

# Fail when an entry point has no annotation (or no ticket, with jira.require_ticket), or a tag is unknown
featuretag lint --dir ./backend
```

`--format json` output:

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

## Example

[`example/`](example) is a small backend with the layout `grpc/ service/ store/ store/pg/ worker/`.
It has feature-gated e2e suites, and [`.github/workflows/ci.yml`](.github/workflows/ci.yml) wires
it to `featuretag` the way your own repository would. `go test ./...` at the root runs `Select` and
`Lint` against it.

## License

[MIT](LICENSE)
