# How To: Inspect Blast Radius & Handle Mandatory Field Changes

Before or after editing shared `store` queries, `service` methods, or RPC/event request structs, use `featuretag blast` to see every product feature, Jira ticket, and **unannotated** entry point your change reaches.

---

## 1. Check Blast Radius of Uncommitted or Branch Changes

```bash
# Uncommitted working-tree changes vs HEAD (remember `git add -N` for brand-new files)
featuretag blast --dir ./backend --worktree --base HEAD

# Current branch changes vs origin/main (human-readable call chains)
featuretag blast --dir ./backend --base origin/main

# Machine-readable JSON (for scripts and coding agents)
featuretag blast --dir ./backend --base origin/main --format json

# Open the interactive Blast-Radius TUI tab directly
featuretag blast --dir ./backend --tui
```

Example text output:

```text
(*store/pg.DB).GetUser (changed at store/pg/user.go:14)
    [billing] (BILL-201) (*grpc.BillingServer).CreateInvoice → (*service.BillingService).Issue → (*store/pg.DB).GetUser
    [notification] (NOTIF-7) (*worker.InvoicePaidConsumer).Handle → (*service.Notifier).InvoicePaid → (*store/pg.DB).GetUser
    [user] (USER-11) (*grpc.UserServer).GetUser → (*service.UserService).Get → (*store/pg.DB).GetUser
    [UNANNOTATED] (*grpc.BillingServer).RefundInvoice → (*service.BillingService).Refund → (*store/pg.DB).GetUser

unannotated callers reached (1):
  - (*grpc.BillingServer).RefundInvoice (grpc/billing.go:55) [entry_pkgs]

high-fanout //featuretag:all candidates (1):
  - (*store/pg.DB).GetUser (store/pg/user.go:11): reaches 4 entry points across 3 features
selected: all
```

---

## 2. Query Blast Radius *Before* Editing Any Function, File, or Package

You don't need a Git diff to explore impact—pass any function/method name, struct, package, or `file.go:line` directly to `featuretag blast`:

```bash
# By method or function name
featuretag blast --dir ./backend "DB.GetUser"
featuretag blast --dir ./backend "(*store/pg.DB).MarkInvoicePaid"

# By file or specific line
featuretag blast --dir ./backend "store/pg/invoice.go:25"

# By package (every function in store/pg)
featuretag blast --dir ./backend "store/pg"
```

In the TUI (`2 Blast Radius` tab), press **`/`** to fuzzy-search across all functions, methods, structs, and struct fields in the module.

---

## 3. Adjusting a Mandatory Field `X` on RPC `Y` Shared Across Processes `A`, `B`, `C`

A common high-risk change is making a field `X` (e.g., `TaxID` or `AmountCents`) mandatory, tightening its validation, or changing its semantics on an RPC request, event struct, or shared DTO `T` when background workers, cron jobs, or other handlers (`A`, `B`, `C`) also construct or consume `T`.

### Step 1: Run a Struct-Field Blast Query (`<Struct>.<Field>`)

```bash
featuretag blast --dir ./backend "CreateInvoiceRequest.TaxID" --format json
```

Unlike a coarse struct-level search, `featuretag blast "<Struct>.<Field>"` uses Go `TypesInfo` and AST inspection to trace **only** that field across the module:

1. **Direct field readers & writers:** Every process accessing `req.TaxID` or `CreateInvoiceRequest{TaxID: ...}` ( while ignoring handlers that only touch `req.UserID` on the same struct).
2. **Protobuf-style getters:** Every process calling `req.GetTaxID()`, walking from `GetTaxID` up through its callers to their entry points.
3. **Callers constructing `<Struct>{...}` that *omit* `Field X`:** Surfaces traces such as:
   ```text
   constructs CreateInvoiceRequest omitting field TaxID at worker/recurring.go:42
   ```
   Any cron job, test fixture, or internal producer omitting `TaxID` would fail once `TaxID` becomes mandatory!

### Step 2: Check Cross-Process Wire Boundaries

Static Go SSA analyzes packages inside one Go module. When `Field X` crosses serialized boundaries (gRPC `.proto`, HTTP JSON, Kafka/PubSub/NATS topics, or separate microservice `go.mod` modules):

1. Check `.proto` definitions and validation annotations (`buf.validate`, `required`, field numbers) plus `json:"..."` / `db:"..."` tags.
2. Search sibling binaries (`cmd/*`) or microservice repos for the wire field name (e.g., `tax_id`) and protobuf getter (`GetTaxID`) to ensure every producer populates `X` before enforcing mandatory rejection in RPC `Y`.

---

## 4. Acting on Unannotated Callers & High-Fanout Helpers

When `featuretag blast` reports gaps:

- **`unannotated_entry_points`:** A changed function reached an RPC handler or worker with no `//featuretag:` comment (which causes `select` with `--fail-open` to fall back to `all`).
  - **In the TUI (`2 Blast Radius`):** Press **`a`** to pre-select those exact unannotated callers and jump straight into `1 Annotate`.
  - **Via CLI:** Run `featuretag annotate --service <ServerName>` or add `//featuretag:<tags> // <JIRA-KEY>` directly.
- **`high_fanout_candidates`:** A shared non-entry function (such as a DB transaction helper or middleware) fans out across many entry points/features.
  - **In the TUI (`2 Blast Radius`):** Highlight the candidate and press **`A`** to annotate it with `//featuretag:all // shared high-fanout helper`.
- **Understanding `all_reasons`:** Whenever `"all": true` is returned by `select --format json` or `blast --format json`, check `"all_reasons"` to see the exact cause:
  - `"<path> matches AllOn"` (e.g., `go.mod` or SQL migrations changed)
  - `"<func> is tagged //featuretag:all"`
  - `"<func> reaches no annotated entry point"` (`--fail-open`)
  - `"<file> is not in the loaded packages"`
