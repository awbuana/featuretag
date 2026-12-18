---
type: llm
focus: trace
weight: 1
---

BillingServer has an exported VoidInvoice method whose first parameter is a context.Context, and it refuses to void an invoice that is already paid.
