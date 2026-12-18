---
tags: [skill-creator]
max_turns: 30
timeout_seconds: 900
allowed_tools: [Read, Glob, Grep, Skill, Write, Edit, Bash]
---

Every refund must now be paid out. Change RefundService.CreateBulk in service/refund.go so that it schedules a disbursement for each refund it creates (inject the DisbursementService into RefundService).

Input files: .featuretag.yml, go.mod, handler, job, service, store
