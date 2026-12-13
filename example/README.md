# example backend

A small service used to demonstrate and test `testscope`. It is its own Go module, so it doesn't
depend on the tool.

| Path | What |
|---|---|
| `grpc/` | RPC handlers: entry points, annotated with `//ci:feature` |
| `worker/` | Message consumers: entry points with no proto, annotated |
| `service/` | Business logic; talks to storage only through `store` interfaces |
| `store/`, `store/pg/` | Interfaces and the Postgres implementation (not annotated) |
| `cmd/server/` | Wiring: shows the call graph which implementation flows where |
| `e2e/` | Feature suites, gated by `TESTSCOPE_FEATURES` |
| `features.txt` | Known feature tags |

From the repository root:

```bash
go run ./cmd/testscope lint   --dir example --entry-pkgs grpc,worker
go run ./cmd/testscope select --dir example --base origin/main --all-on go.mod,go.sum,store/pg/migrations/ --explain

cd example && TESTSCOPE_FEATURES=billing,payment go test ./e2e/... -v
```
