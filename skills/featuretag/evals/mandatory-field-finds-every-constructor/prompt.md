---
tags: [skill-creator]
max_turns: 30
timeout_seconds: 900
allowed_tools: [Read, Glob, Grep, Skill, Write, Edit, Bash]
---

Refunds must now record why they were issued. Add a Reason field to store.Refund and make RefundService.CreateBulk reject any refund whose Reason is empty.

Input files: .featuretag.yml, go.mod, handler, job, service, store
