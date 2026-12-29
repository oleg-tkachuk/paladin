package paladintest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"net/http"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	commonv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"
	"github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1/paladindatav1connect"
	"github.com/oleg-tkachuk/paladin/sdk/go/paladin"
)

// errKeyReused is the server's answer to a key reused for another request.
var errKeyReused = withErrorReason(connect.NewError(connect.CodeInvalidArgument,
	"idempotency: this Idempotency-Key was already used for a different request to this method; "+
		"use a new key for a new request"), commonv1.ErrorReason_ERROR_REASON_IDEMPOTENCY_KEY_REUSED)

// presigns are the calls that sign a new URL whatever key they carry, as on
// the server.
var presigns = map[string]bool{
	paladindatav1connect.ObjectServiceDownloadObjectProcedure:       true,
	paladindatav1connect.PresignServicePresignDownloadProcedure:     true,
	paladindatav1connect.MultipartUploadServicePresignPartProcedure: true,
}

// memoise answers a call the way the server's idempotency interceptor does: a
// call the contract declares free of side effects, or that only signs a URL,
// runs as it is; one with a
// key replays the response first given to the same request with that key, and
// is refused when the key last went with a different request. A test that
// shares one key across requests fails here as it would against Paladin.
func (s *Server) memoise(ctx context.Context, spec connect.Spec, header http.Header, req proto.Message,
	next unaryHandler,
) (proto.Message, error) {
	if spec.IdempotencyLevel == connect.IdempotencyNoSideEffects || presigns[spec.Procedure] {
		return next(ctx, spec, req)
	}
	key := header.Get(paladin.HeaderIdempotencyKey)
	if key == "" {
		return next(ctx, spec, req)
	}
	encoded, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	if err != nil {
		return next(ctx, spec, req)
	}
	sum := sha256.Sum256(encoded)
	slot := spec.Procedure + "\x00" + key

	s.mu.Lock()
	prior, seen := s.replays[slot]
	s.mu.Unlock()
	if seen {
		if !bytes.Equal(prior.fingerprint, sum[:]) {
			return nil, errKeyReused
		}
		return prior.response, nil
	}
	resp, err := next(ctx, spec, req)
	if err != nil {
		return resp, err
	}
	s.mu.Lock()
	s.replays[slot] = replay{fingerprint: sum[:], response: resp}
	s.mu.Unlock()
	return resp, nil
}
