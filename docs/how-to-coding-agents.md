# How To: Automate Annotations with Coding Agents (`SKILL.md` & `AGENTS.md`)

Once your repository uses `featuretag`, you shouldn't have to annotate new endpoints by hand or remind your AI coding assistant about `//featuretag:` syntax. Installing `featuretag`'s embedded **Skill**, optional **Workspace Rules**, and **`Stop` Lint Hooks** lets Antigravity (`agy` / IDE / App), Claude Code (`claude`), and `.agents`-compatible coding agents maintain annotations and inspect blast radius automatically.

---

## 1. Install the Agent Skill (`SKILL.md`)

Run `featuretag skill install` in your repository root:

```bash
# Writes .agents/skills/featuretag/SKILL.md and .claude/skills/featuretag/SKILL.md
featuretag skill install --dir ./backend

# Or install only for Antigravity (`agy`) or only for Claude Code (`claude`)
featuretag skill install --dir ./backend --target agy
featuretag skill install --dir ./backend --target claude

# Or install globally across all projects on your machine
featuretag skill install --global
```

You can also install the skill directly from GitHub via the ecosystem `skills` CLI:

```bash
npx skills add awbuana/featuretag
```

---

## 2. Add Always-On Rules (`AGENTS.md`, `.agents/rules/`)

While `SKILL.md` loads on demand through progressive disclosure, an always-on rule ensures the coding agent remembers to check `featuretag` even when your prompt is simply *"Add a `RefundInvoice` gRPC endpoint"* without mentioning `featuretag`.

### Permission-Gated `AGENTS.md` Updates

`featuretag` never silently alters your root `AGENTS.md`:

- **Interactive terminal:** `featuretag skill install` prompts before touching `AGENTS.md`:
  ```text
  Allow featuretag to add annotation & RPC field blast-radius guidelines to AGENTS.md? [y/N]:
  ```
- **Setup wizard:** on the install step, tick **Add the reminder to AGENTS.md**.
- **Non-interactive CLI / scripts:** Pass `--agents-md` explicitly to opt in, or `--no-agents-md` to skip without prompting:
  ```bash
  featuretag skill install --dir ./backend --agents-md --with-rule
  ```

When allowed, `featuretag` wraps its guidelines in `<!-- featuretag:rule:start -->` ... `<!-- featuretag:rule:end -->` HTML comments so re-running `skill install` updates the section idempotently without disturbing the rest of your `AGENTS.md`. `AGENTS.md` is the single standard rule file for every agent; `featuretag` never writes `CLAUDE.md`. Claude Code 2.1.277+ reads `AGENTS.md` natively when the project has no `CLAUDE.md`; if you keep a `CLAUDE.md`, add `@AGENTS.md` to it so the rule still loads.

---

## 3. Guarantee Zero Missing Annotations with `--with-hook`

Because `featuretag lint` uses a parallel byte-filtered AST scan (typically completing in milliseconds), you can wire it as an automatic lifecycle check so an agent never finishes a turn leaving an unannotated handler behind:

```bash
featuretag skill install --dir ./backend --with-rule --with-hook
```

`--with-hook` configures:

1. **Antigravity `Stop` hook (`.agents/hooks.json`):** Runs `featuretag skill stop-hook --agent agy` when a turn finishes. If `.featuretag.yml` exists and `featuretag lint` reports missing/invalid annotations, it returns `{"decision":"continue","reason":"..."}` once so the agent fixes the annotation automatically before stopping (and checks `continuationActive` so it never loops infinitely).
2. **Claude Code `Stop` hook (`.claude/settings.json`):** Runs `featuretag skill stop-hook --agent claude`, blocking turn completion once with the exact `lint` problems if an entry point was left unannotated.
3. **Git `pre-commit` hook (`.git/hooks/pre-commit`):** Appends an idempotent `featuretag lint` check when `.git/hooks` is present.

---

## 4. How the Coding Agent Operates Under the Hood

Both `SKILL.md` and the `AGENTS.md` rule establish a strict division of labor so the coding agent stays fast and accurate:

1. **The coding agent edits Go comments directly itself:**
   - Because the coding agent already has file-editing tools and full context of the code it just wrote, it writes `//featuretag:<tags>[ // <JIRA-KEY>]` directly in the Go doc comment.
   - It **never** opens `featuretag tui` (which would block a headless agent terminal) and avoids `--one-shot` (which would spawn an unnecessary nested AI CLI).
2. **The coding agent calls `featuretag` CLI for deterministic static analysis:**
   - **RPC / DTO mandatory field changes:** Runs `featuretag blast "<Struct>.<Field>" --format json` to find every direct reader, protobuf getter (`Get<Field>()`), and composite literal omitting the field across processes `A`, `B`, `C`, plus checks `.proto` / JSON / broker wire keys.
   - **Shared `store` / `service` edits:** Runs `featuretag blast --worktree --base HEAD --format json` to inspect affected features, run the affected Playwright tests with `--grep "$(featuretag select --base HEAD --worktree --format grep)"`, and tag any `unannotated_entry_points`.
   - **Handler context & Git-mined Jira tickets:** Runs `featuretag annotate --format json` (instant static dossier, zero nested AI call) and extracts real Jira keys from the prompt or Git branch/commits—asking you instead of inventing fake ticket keys when `jira.require_ticket: true` is enabled.
   - **Final check:** Runs `featuretag lint` and ensures exit code `0`.
