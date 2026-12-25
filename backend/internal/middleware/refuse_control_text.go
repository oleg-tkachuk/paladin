package middleware

import (
	"context"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/unary"
	"github.com/oleg-tkachuk/paladin/backend/internal/controltext"
	"github.com/oleg-tkachuk/paladin/backend/internal/rpcerr"
)

// RefuseControlText refuses a request any of whose strings holds a control
// character other than tab, line feed and carriage return, as InvalidArgument
// naming the field: "key: holds a control character". PostgreSQL stores no NUL
// in text and jsonb refuses \u0000, so that one, accepted, fails at the store
// and comes back as Internal — a server error for the client's own input. The
// rest would be stored, and run as escape sequences on the terminal of whoever
// prints the audit log or an object's metadata. Refused here, once, no handler
// and no interceptor after this one reads them.
//
// The refusal never holds the value, and is a rpcerr.Refusal, which
// LogOutcome logs once, at Warn. Bytes fields are not text and pass.
//
// Install it as soon as the principal is known, ahead of every interceptor
// that reads the request: the tenant freeze and the quota check look up names
// the request carries, and the iam plane's audit stores the request in jsonb.
// Unary only, as the contract declares no streaming RPC; a stream passes
// through unchecked.
func RefuseControlText() connect.ServerInterceptor {
	return unary.Interceptor(func(next unary.Func) unary.Func {
		return func(ctx context.Context, spec connect.Spec, req proto.Message) (proto.Message, error) {
			if err := checkControlText(req); err != nil {
				return nil, err
			}
			return next(ctx, spec, req)
		}
	}, nil)
}

// checkControlText is RefuseControlText's verdict on one request message.
func checkControlText(req proto.Message) error {
	if found := controltext.Find(req.ProtoReflect()); found != nil {
		return rpcerr.New(connect.CodeInvalidArgument, found)
	}
	return nil
}
