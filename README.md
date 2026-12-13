# testscope

Run only the e2e suites a change can affect, even when the change sits deep in the store layer.

Annotate your entry points (RPC handlers, consumers, cron jobs) with `//ci:feature`. `testscope`
does the following:

1. Maps a git diff to the Go functions it touches.
2. Walks the call graph **backwards**, through interface calls, until it reaches the annotated
   entry points.
3. Prints the union of their tags.

The code in between (services, stores, helpers) needs no annotation.

```
store/pg.(*DB).GetUser changed
  [billing]      grpc.(*BillingServer).CreateInvoice  → service.(*BillingService).Issue → store/pg.(*DB).GetUser
  [notification] worker.(*InvoicePaidConsumer).Handle → service.(*Notifier).InvoicePaid → store/pg.(*DB).GetUser
  [user]         grpc.(*UserServer).GetUser           → service.(*UserService).Get    → store/pg.(*DB).GetUser
selected: billing,notification,user
```

## Install

```bash
go install github.com/awbuana/testscope/cmd/testscope@latest   # CLI
go get github.com/awbuana/testscope                             # library
```

## Annotate entry points

```go
// PayInvoice handles /billing.v1.BillingService/PayInvoice.
//
//ci:feature billing
//ci:feature payment
func (s *BillingServer) PayInvoice(ctx context.Context, req *PayInvoiceRequest) (*Empty, error) {
```

- **Placement.** There is no space after `//`, so gofmt treats the line as a directive: it keeps
  the line at the end of the doc comment and godoc hides it.
- **Several tags.** Separate tags with spaces or commas, or use several directive lines.
- **`//ci:feature all`** is optional. Use it on shared code whose real blast radius is wider than
  its call graph, such as a transaction helper or connection settings. Any change that reaches it
  selects every suite.
- **Known tags.** List every tag in a `features.txt` in the module root. Unknown tags are errors.

## CLI

```bash
# Features touched by this branch (stdout: "billing,payment", "all" or empty)
testscope select --dir ./backend --base origin/main --explain

# Uncommitted changes only
testscope select --dir ./backend --base HEAD --worktree

# Fail when an exported method in these packages has no directive, or a tag is unknown
testscope lint --dir ./backend --entry-pkgs grpc,worker
```

| `select` flag | Default | Meaning |
|---|---|---|
| `--dir` | `.` | Go module to analyze. The flags below take paths relative to it. |
| `--base` / `--head` | `origin/main` / `HEAD` | Compare `base...head`, from the merge base. |
| `--all-on` | `go.mod,go.sum,*.proto` | Changed paths that select every feature: a `dir/` prefix, a path or a glob. |
| `--ignore` | | Changed paths that select nothing. |
| `--algo` | `vta` | `vta` follows which types flow into each interface. `cha` links every implementation: more edges, never fewer. |
| `--fail-open` | `true` | Select `all` when a changed function reaches no annotated entry point. |
| `--features` | `features.txt` | Known tags. A missing file skips the check. |

## Library

```go
opts := testscope.DefaultOptions()
opts.Dir = "./backend"
opts.AllOn = append(opts.AllOn, "store/pg/migrations/")

diff, err := testscope.GitDiff(opts.Dir, "origin/main", "HEAD")
if err != nil { ... }
sel, err := testscope.Select(opts, diff)
if err != nil { ... }

sel.Explain(os.Stderr)
fmt.Println(sel.All, sel.Features) // false [billing payment]

opts.EntryPkgs = []string{"grpc", "worker"}
report, err := testscope.Lint(opts) // report.Problems lists missing/unknown tags
```

`Select` accepts any `*Diff`, so you can feed it from `ParseDiff` (raw `git diff --unified=0`
output) or build one yourself. `ParseDirective` exposes the directive parser.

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
- The change reaches a `//ci:feature all` function.

### Limitations

- **Reflection and dynamic registration.** Static analysis can't see code reached through
  reflection or handlers registered dynamically. Keep a nightly full run.
- **Async hops.** The walk can't follow a message across a broker, so every consumer needs its own
  directive. `lint --entry-pkgs` enforces this.
- **Untracked files.** `--worktree` doesn't include untracked files. Commit or `git add -N` them
  first.

## Example

[`example/`](example) is a small backend with the layout `grpc/ service/ store/ store/pg/ worker/`.
It has feature-gated e2e suites, and [`.github/workflows/ci.yml`](.github/workflows/ci.yml) wires
it to `testscope` the way your own repository would. `go test ./...` at the root runs `Select` and
`Lint` against it.
