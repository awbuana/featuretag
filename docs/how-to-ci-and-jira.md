# How To: Run Selective Tests in CI & Trace Jira Tickets

This guide shows how to wire `featuretag` into CI to gate test suites by affected feature, post rich PR blast-radius & Jira summaries, and troubleshoot common `lint` and `select` errors.

---

## 1. GitHub Actions Workflow (`lint` + `select` + Selective Suites)

Important CI requirements:
- Checkout with **`fetch-depth: 0`** so `git diff origin/<base>...HEAD` can compute the merge base.
- Keep a **nightly (or `main` branch) full test run** (`FEATURETAG_FEATURES=all`) as a safety net for reflection or dynamic registration that static analysis cannot see.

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
            featuretag select --dir ./backend \
              --base "origin/${{ github.base_ref }}" --explain --format json > "$RUNNER_TEMP/select.json"
            features=$(jq -r .selected "$RUNNER_TEMP/select.json")
            all=$(jq -r .all "$RUNNER_TEMP/select.json")
            {
              echo "### Affected features: \`${features:-none}\`"
              if [ "$all" = "true" ]; then
                echo
                echo "**Why \`all\` was selected:**"
                jq -r '.all_reasons[] | "- \(.)"' "$RUNNER_TEMP/select.json"
              fi
              if [ "$(jq '.details | length' "$RUNNER_TEMP/select.json")" -gt 0 ]; then
                echo
                echo "| Feature | Jira tickets | Reached entry points |"
                echo "|---|---|---|"
                jq -r '.details[] | "| `\(.feature)` | \(.tickets | join(", ")) | \(.entry_points | join(", ")) |"' "$RUNNER_TEMP/select.json"
              fi
            } >> "$GITHUB_STEP_SUMMARY"
          else
            features=all
            echo "### Affected features: \`all\` (push or nightly schedule)" >> "$GITHUB_STEP_SUMMARY"
          fi
          echo "features=$features" >> "$GITHUB_OUTPUT"

  e2e:
    needs: scope
    if: needs.scope.outputs.features != ''
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with:
          go-version: "1.27.x"
      - name: Run selected feature suites (${{ needs.scope.outputs.features }})
        working-directory: backend
        env:
          FEATURETAG_FEATURES: ${{ needs.scope.outputs.features }}
        run: go test ./e2e/... -v
```

Note what `needs.scope.outputs.features` produces:
- **`""` (empty):** Only docs, comments outside code, ignored paths (`ignore`), or `*_test.go` files changed—the `e2e` job is skipped cleanly (`if: needs.scope.outputs.features != ''`).
- **`"billing,payment"`:** Only those feature suites run.
- **`"all"`:** Every feature suite runs, and `all_reasons` in the job summary explains why.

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
| `unknown feature "paymnet" on ...` | Tag is not listed in `features_file` (`features.txt`) | Fix the typo or add the new feature tag to `features.txt` |
| `(*grpc.S).Refund has no //featuretag: annotation` | New exported method added in `entry_pkgs` without a directive (or blank line between comment and `func`) | Attach `//featuretag:...` directly in the method's doc comment with no blank line above `func` |
| `select` outputs `all` unexpectedly | Check `featuretag select --explain` or `.all_reasons` in `--format json` | Usually a `go.mod`/`.proto` change (`all_on`), a `//featuretag:all` helper, or an unannotated caller triggering `--fail-open` |
| `--worktree` ignores a brand-new `.go` file | Git excludes untracked files from `git diff` | Run `git add -N <new-file.go>` (intent-to-add) before running `--worktree` |
