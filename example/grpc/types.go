// Package grpc holds the RPC handlers.
//
// In a real service these methods implement the protoc-generated XxxServer
// interfaces. Plain request/response structs keep this POC free of codegen;
// the //featuretag: annotations work the same either way.
package grpc

type RegisterUserRequest struct {
	Email string
	Name  string
}

type GetUserRequest struct {
	ID int64
}

type UserReply struct {
	ID    int64
	Email string
	Name  string
}

type CreateInvoiceRequest struct {
	UserID      int64
	AmountCents int64
}

type GetInvoiceRequest struct {
	ID int64
}

type PayInvoiceRequest struct {
	ID int64
}

type InvoiceReply struct {
	ID          int64
	UserID      int64
	AmountCents int64
	Status      string
}

type Empty struct{}
