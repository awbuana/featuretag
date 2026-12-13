# example backend

A small service used to demonstrate and test `featuretag`. It is its own Go module, so it doesn't
depend on the tool.

| Path | What |
|---|---|
| `grpc/` | RPC handlers: entry points, annotated with `//featuretag:<tags>` |
| `worker/` | Message consumers: entry points with no proto, annotated |
| `service/` | Business logic; talks to storage only through `store` interfaces |
| `store/`, `store/pg/` | Interfaces and the Postgres implementation (not annotated) |
| `cmd/server/` | Wiring: shows the call graph which implementation flows where |
| `e2e/` | Feature suites, gated by `FEATURETAG_FEATURES` |
| `features.txt` | Allowed feature tags (opt-in via `features_file`) |
| `.featuretag.yml` | Which packages need tags (`entry_pkgs`), whether they need a Jira ticket (`jira.require_ticket`), and which paths select everything (`all_on`) |

From the repository root:

```bash
go run ./cmd/featuretag lint   --dir example
go run ./cmd/featuretag select --dir example --base origin/main --explain

cd example && FEATURETAG_FEATURES=billing,payment go test ./e2e/... -v
```
