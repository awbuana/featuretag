---
tags: [skill-creator]
max_turns: 30
timeout_seconds: 900
allowed_tools: [Read, Glob, Grep, Skill, Write, Edit, Bash]
---

add a ResendDisbursement handler on PayoutHandler that re-sends a failed disbursement by id (use the disbursement service's Resend)

Input files: .featuretag.yml, go.mod, handler, service, store
