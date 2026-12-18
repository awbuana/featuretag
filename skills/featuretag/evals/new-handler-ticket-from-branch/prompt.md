---
tags: [skill-creator]
max_turns: 30
timeout_seconds: 900
allowed_tools: [Read, Glob, Grep, Skill, Write, Edit, Bash]
---

Add a VoidInvoice RPC to BillingServer that voids an open invoice by id (an invoice that is already paid can't be voided).

Input files: .featuretag.yml, README.md, cmd, e2e, go.mod, grpc, service, store, worker
