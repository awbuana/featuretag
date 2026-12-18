---
type: llm
focus: trace
weight: 1
---

A txn package exists with a WithTx(ctx, fn) function, and the refund, disbursement and commission services call it for their writes.
