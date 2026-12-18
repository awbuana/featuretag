# `featuretag` How-To Guides

Step-by-step operational guides for setting up, using, and automating `featuretag` across local development, AI coding agents, and CI pipelines.

| Guide | When to Use It |
|---|---|
| **[Day-0 Repository Setup & Bulk Annotation](how-to-day0-setup.md)** | Onboarding an existing unannotated Go service—via the setup wizard (`featuretag init`), one gRPC service at a time (`--service BillingServer`), or headless `--one-shot --apply`, plus gating Playwright tests with `--format grep`. |
| **[Inspect Blast Radius & Mandatory Field Changes](how-to-blast-radius.md)** | Checking affected features, unannotated callers, and high-fanout `//featuretag:all` candidates on uncommitted/branch diffs, symbols, or mandatory RPC/DTO struct fields (`featuretag blast "CreateInvoiceRequest.TaxID"`) shared across processes `A`, `B`, `C`. |
| **[Automate Annotations with Coding Agents](how-to-coding-agents.md)** | Installing `SKILL.md` for Antigravity (`agy` / IDE / App) and Claude Code (`claude`), granting permission to update `AGENTS.md`, and enabling sub-second `Stop` / `pre-commit` lint hooks so coding agents annotate handlers themselves. |
| **[CI Selective Testing & Jira Traceability](how-to-ci-and-jira.md)** | Wiring `featuretag lint` and `featuretag select` into GitHub Actions to run only the affected Playwright tests (with PR feature/Jira/`all_reasons` job summaries and nightly full runs) and troubleshooting common errors. |
