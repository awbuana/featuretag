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
| `features.txt` | Allowed feature tags (opt-in via `features_file`) |
| `.testscope.yml` | Which packages need tags (`entry_pkgs`) and which paths select everything (`all_on`) |

From the repository root:

```bash
go run ./cmd/testscope lint   --dir example
go run ./cmd/testscope select --dir example --base origin/main --explain

cd example && TESTSCOPE_FEATURES=billing,payment go test ./e2e/... -v
```
