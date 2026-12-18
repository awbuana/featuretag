---
tags: [skill-creator]
max_turns: 30
timeout_seconds: 900
allowed_tools: [Read, Glob, Grep, Skill, Write, Edit, Bash]
---

Add a txn package with a WithTx(ctx, fn) helper and make every service write (refund inserts, disbursement inserts, commission reversals) go through it.

Input files: .featuretag.yml, go.mod, handler, job, service, store
