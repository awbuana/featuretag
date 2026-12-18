---
type: llm
focus: trace
weight: 1
---

RefundService.Create and PayoutHandler.CreateBulkRefund both pass a Reason through (CreateRefundRequest and the bulk request items gain a Reason field, or an equivalent).
