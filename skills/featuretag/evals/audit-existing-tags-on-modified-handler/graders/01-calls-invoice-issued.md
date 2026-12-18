---
type: llm
focus: trace
weight: 1
---

BillingServer.CreateInvoice in grpc/billing.go calls the notifier's InvoiceIssued method after the invoice is issued.
