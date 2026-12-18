---
tags: [skill-creator]
max_turns: 30
timeout_seconds: 900
allowed_tools: [Read, Glob, Grep, Skill, Write, Edit, Bash]
---

When an invoice is created, the customer should get an email about it. Add an InvoiceIssued method to the Notifier in service/notification.go and have BillingServer.CreateInvoice in grpc/billing.go call it after the invoice is issued (wire the notifier into BillingServer and cmd/server/main.go).

Input files: .featuretag.yml, README.md, cmd, e2e, go.mod, grpc, service, store, worker
