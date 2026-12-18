# How To: Run Selective Tests in CI & Trace Jira Tickets

This guide shows how to wire `featuretag` into CI to gate test suites by affected feature, post rich PR blast-radius & Jira summaries, and troubleshoot common `lint` and `select` errors.

---

## 1. GitHub Actions Workflow (`lint` + `select` + Selective Suites)

Important CI requirements:
- Checkout with **`fetch-depth: 0`** so `git diff origin/<base>...HEAD` can compute the merge base.
- Keep a **nightly (or `main` branch) full test run** (`--grep '.*'`, or no `--grep`) as a safety net for reflection or dynamic registration that static analysis cannot see.

```yaml
name: ci

on:
  pull_request:
  push:
    branches: [main]
  schedule:
    - cron: "0 2 * * *" # nightly full run safety net

jobs:
  scope:
    runs-on: ubuntu-latest
    outputs:
      features: ${{ steps.select.outputs.features }}
      grep: ${{ steps.select.outputs.grep }}
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0
      - uses: actions/setup-go@v5
        with:
          go-version: "1.27.x"
      - run: go install github.com/awbuana/featuretag/cmd/featuretag@latest

      - name: Lint featuretag annotations
        run: featuretag lint --dir ./backend

      - name: Select affected features
        id: select
        run: |
          if [ "${{ github.event_name }}" = "pull_request" ]; then
            # --summary appends features, why "all" was chosen, Jira tickets,
            # entry points and call paths to the job summary as Markdown.
            featuretag select --dir ./backend --base "origin/${{ github.base_ref }}" \
              --format json --summary "$GITHUB_STEP_SUMMARY" > "$RUNNER_TEMP/select.json"
            features=$(jq -r .selected "$RUNNER_TEMP/select.json")
            grep=$(jq -r .grep "$RUNNER_TEMP/select.json")
          else
            features=all
            grep='.*'
            echo "### featuretag: \`all\` (push or nightly schedule)" >> "$GITHUB_STEP_SUMMARY"
          fi
          echo "features=$features" >> "$GITHUB_OUTPUT"
          echo "grep=$grep" >> "$GITHUB_OUTPUT"

  api-tests:
    needs: scope
    if: needs.scope.outputs.grep != ''
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-node@v4
      - run: npm ci && npx playwright install --with-deps
      - name: Run selected feature tests (${{ needs.scope.outputs.features }})
        env:
          GREP: ${{ needs.scope.outputs.grep }}
        run: npx playwright test --grep "$GREP"
```

Tag each Playwright test with the features it covers, using the same names as the Go annotations:

```ts
test('pays an invoice', { tag: '@billing' }, async ({ request }) => { /* ... */ });
```

What `needs.scope.outputs.grep` holds:
- **`""` (empty):** Only docs, comments outside code, ignored paths (`ignore`), or `*_test.go` files changed. The `api-tests` job is skipped (`if: needs.scope.outputs.grep != ''`). Keep this guard: Playwright with no `--grep` runs every test.
- **`@(?:billing|payment)(?![\w-])`:** Only tests tagged `@billing` or `@payment` run. A tag matches only as a whole, so `@user` does not match `@user_admin`.
- **`.*`:** Every test runs, and the job summary explains why `all` was selected.

---

## 2. Enforcing & Querying Jira Tickets

Enable ticket enforcement in `.featuretag.yml`:

```yaml
entry_pkgs:
  - grpc/...
  - worker/...

jira:
  require_ticket: true
```

- **Accepted Jira key syntax:** `\b[A-Z][A-Z0-9_]+-[0-9]+\b` inside the explanation after a second `//`:
  ```go
  //featuretag:billing,payment // PAY-123 follow-up refund edge cases in PAY-140
  func (s *BillingServer) PayInvoice(ctx context.Context, req *PayInvoiceRequest) (*Empty, error) {
  ```
- **Shared `//featuretag:all` helpers outside `entry_pkgs`** (such as `store/pg.(*DB).withTx`) do **not** require a Jira ticket even when `jira.require_ticket: true` is set—only exported methods on exported receivers inside `entry_pkgs` require one.

---

## 3. Troubleshooting Common Errors

| Symptom / Error | Cause | Fix |
|---|---|---|
| `write //featuretag: without a space after //` | Wrote `// featuretag:billing` with a space or tab after `//` | Remove the space: `//featuretag:billing` (makes it a proper Go directive) |
| `tags are comma-separated without spaces; put an explanation after "//"` | Space between tags (`billing, payment`) or ticket without `//` (`//featuretag:billing PAY-123`) | Write `//featuretag:billing,payment // PAY-123` |
| `invalid tag "Billing"` | Uppercase letters or leading `-`/`_` | Use lowercase matching `^[a-z0-9][a-z0-9_-]*$` |
| `unknown feature "paymnet" on ...` | Tag is not listed under `features:` in `.featuretag.yml` | Fix the typo or add the new feature tag to the list |
| `(*grpc.S).Refund has no //featuretag: annotation` | New handler added in `entry_pkgs` without a directive (or blank line between comment and `func`) | Attach `//featuretag:...` directly in the method's doc comment with no blank line above `func` |
| `select` outputs `all` unexpectedly | Check `featuretag select --explain` or `.all_reasons` in `--format json` | Usually a `go.mod`/`.proto` change (`all_on`), a `//featuretag:all` helper, or an unannotated caller triggering `--fail-open` |
| `--worktree` ignores a brand-new `.go` file | Git excludes untracked files from `git diff` | Run `git add -N <new-file.go>` (intent-to-add) before running `--worktree` |
