# testscope

Run only the e2e suites a change can affect, even when the change sits deep in the store layer.

`testscope` maps a git diff to the Go functions it touches, walks the call graph **backwards**
(through interfaces) until it reaches entry points annotated with `//ci:feature`, and prints
the union of their feature tags. CI feeds that list to the e2e job.

```
store/pg.(*DB).GetUser changed
  ← service.(*BillingService).Issue   ← grpc.(*BillingServer).CreateInvoice  //ci:feature billing
  ← service.(*Notifier).InvoicePaid   ← worker.(*InvoicePaidConsumer).Handle //ci:feature notification
  ← service.(*UserService).Get        ← grpc.(*UserServer).GetUser           //ci:feature user
=> TESTSCOPE_FEATURES=billing,notification,user
```

## Layout

| Path | What |
|---|---|
| `grpc/` | RPC handlers: entry points, annotated |
| `worker/` | Message consumers: entry points with no proto, annotated |
| `service/` | Business logic; talks to storage only through `store` interfaces |
| `store/`, `store/pg/` | Interfaces and the Postgres implementation |
| `cmd/server/` | Wiring: lets the call graph see which implementation flows where |
| `e2e/` | Feature suites, gated by `TESTSCOPE_FEATURES` |
| `tools/testscope/` | The analyzer (its own module, so the app does not depend on `x/tools`) |
| `features.txt` | The list of known feature tags |

## Annotating

Put the directive in the doc comment of an entry point. There is no space after `//`, so gofmt
treats it as a directive: it keeps the line at the end of the comment and godoc hides it.

```go
// PayInvoice handles /billing.v1.BillingService/PayInvoice.
//
//ci:feature billing
//ci:feature payment
func (s *BillingServer) PayInvoice(ctx context.Context, req *PayInvoiceRequest) (*Empty, error) {
```

- You can list several tags, separated by spaces or commas, or use several directive lines.
- `//ci:feature all` marks shared code that can break anything, such as `store/pg.(*DB).withTx`.
  Any change that reaches it selects every suite.
- Every tag must be listed in `features.txt`.

For gRPC methods in a real service, a proto method option (`option (ci.feature) = "billing";`)
works as well and is type-checked. Comments are for entry points that have no proto definition:
consumers, cron jobs and workers.

## Usage

```bash
# Which features does my branch touch?
go run -C tools/testscope . select --base origin/main --explain

# Uncommitted changes only
go run -C tools/testscope . select --base HEAD --worktree --explain

# Is every entry point annotated, and is every tag known?
go run -C tools/testscope . lint

# Run the selected suites
TESTSCOPE_FEATURES=billing,payment go test ./e2e/... -v
```

`select` prints a comma-separated list, `all`, or an empty line when no feature is affected.
`--explain` writes the call chains to stderr.

## How a diff becomes features

1. **Diff to lines.** `git diff --unified=0 base...head` gives the changed line ranges.
2. **Lines to seeds.**
   - A changed function is a seed.
   - A changed type, var or const makes every function that references it a seed. For a struct or
     interface, that includes uses of its fields and methods. Example: changing `store.InvoicePaid`
     seeds `(*pg.DB).MarkPaid`.
3. **Call graph.** `golang.org/x/tools` SSA plus **VTA** (`--algo vta`, the default). VTA follows
   which concrete types flow into each interface value, so `service → store.UserStore` resolves to
   `*pg.DB`. `--algo cha` links an interface call to every implementation: it gives more edges and
   never misses one.
4. **Reverse walk.** A breadth-first search over callers stops at each `//ci:feature` function. A
   closure counts as part of the function that creates it, so the closure that `CreateUser` passes
   to `withTx` maps to `user`, not to every caller of `withTx`.

### Rules that select everything

The walk selects every feature (`all`) in these cases:

- A changed path matches `--all-on`. The default list is `go.mod`, `go.sum`,
  `store/pg/migrations/` and `*.proto`.
- A changed function reaches no annotated entry point (`--fail-open`, on by default). The walk
  can't tell what breaks, so it runs everything rather than nothing.
- The change reaches a `//ci:feature all` function.

Changes under `--ignore` select nothing. The default list is `tools/`, `e2e/`, `.github/` and
`*.md`.

## Verified scenarios

| Change | Selected |
|---|---|
| `store/pg` `GetUser` query | `billing,notification,user` |
| `store/pg` `MarkPaid` | `billing,payment` |
| `store.InvoicePaid` const | `billing,payment` |
| `service.formatCents` | `notification` |
| SQL in the closure `CreateUser` passes to `withTx` | `user` |
| `withTx` itself | `all` |
| New migration file | `all` |
| Only `e2e/` or docs | nothing |

`lint` fails in these cases:

- An exported method in `grpc/` or `worker/` has no directive.
- A tag is not in `features.txt`.

## CI

`.github/workflows/ci.yml` runs on every PR:

- `lint`
- `select` against the base branch
- `go test ./e2e/...` with `TESTSCOPE_FEATURES` set to the selected list

Pushes to `main` and the nightly schedule run all features. That is the safety net for anything a
static call graph cannot see.

## Limitations

- **Reflection and dynamic registration.** Static analysis can't see code reached through
  reflection or handlers registered dynamically. The nightly full run covers these.
- **Async hops.** The walk can't follow a message across a broker, so every consumer needs its own
  directive. `lint` enforces this for `--entry-pkgs`.
- **Changed SQL schemas or data.** These don't show up in Go code, so they are handled by
  `--all-on`.
- **Mocks under CHA.** If you keep mocks in non-test packages, CHA links to them as well. VTA
  ignores implementations that are never wired in.
