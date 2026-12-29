// Package rpcerr builds a Connect error that keeps the error it reports, and
// names the errors that are a refusal whatever code they are answered with.
//
// connect-go v2 sends a *connect.Error's message and keeps its cause local:
// connect.NewError(code, err.Error()) sends the text and drops err, so
// errors.Is no longer finds the sentinel a handler wrapped — the contract a
// caller inside the server, or a test, matches on. New sends the same text and
// keeps err as the cause.
package rpcerr

import (
	"errors"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/genproto/googleapis/rpc/errdetails"

	commonv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"
	"github.com/oleg-tkachuk/paladin/sdk/go/paladin"
)

// New is a Connect error with code whose message is err's text and whose
// cause is err.
func New(code connect.Code, err error) *connect.Error {
	return connect.NewError(code, err.Error()).WithCause(err)
}

// WithReason attaches the ErrorInfo for reason to e, for a refusal made where
// no domain error is mapped.
func WithReason(e *connect.Error, reason commonv1.ErrorReason) *connect.Error {
	return WithReasonMetadata(e, reason, nil)
}

// WithReasonMetadata attaches the ErrorInfo for reason, and its metadata, to e.
func WithReasonMetadata(e *connect.Error, reason commonv1.ErrorReason, metadata map[string]string) *connect.Error {
	detail, err := connectproto.NewErrorDetail(&errdetails.ErrorInfo{Reason: reason.String(), Domain: paladin.ErrorDomain, Metadata: metadata})
	if err != nil { // only a message that cannot be marshalled fails, and this one can
		return e
	}
	return e.WithDetail(detail)
}

// Refusal is an error that is a verdict on the request — the server decided,
// and said no — whatever code it is answered with. A provisioning bucket is
// answered Unavailable, so the caller retries, yet nothing on the server
// failed. The package that decides implements it and the failure log reads
// it, and neither imports the other.
type Refusal interface {
	error
	// Refuses marks the error as a refusal. It does nothing.
	Refuses()
}

// Refused reports whether err, however wrapped — a *connect.Error's cause
// included — is a Refusal.
func Refused(err error) bool {
	_, ok := errors.AsType[Refusal](err)
	return ok
}

// Answer is an error that answers the question the request asked rather than
// refusing it: a lookup by key asks whether an object is there, and NotFound
// is the reply. The failure log takes it as routine traffic. Like Refusal, the
// package that decides implements it and the log reads it.
type Answer interface {
	error
	// Answers marks the error as an answer. It does nothing.
	Answers()
}

// Answered reports whether err, however wrapped — a *connect.Error's cause
// included — is an Answer.
func Answered(err error) bool {
	_, ok := errors.AsType[Answer](err)
	return ok
}
