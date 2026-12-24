package middleware

import (
	"context"
	"testing"
	"time"
	"uuid"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/unary/unarytest"
	"github.com/oleg-tkachuk/paladin/backend/internal/rpcmeta"
	datav1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1"
	"github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1/paladindatav1connect"
)

// An RPC the contract promises nothing about has to be decided on: whether a
// repeat without a key does its work twice.
func TestEveryUndeclaredRPCHasAKeyRule(t *testing.T) {
	undeclared := map[string]bool{}
	eachMethod(func(procedure string, _ protoreflect.MethodDescriptor) {
		if !rpcmeta.NeedsIdempotencyKey(procedure) {
			return
		}
		undeclared[procedure] = true
		if _, ok := keyRequired[procedure]; !ok {
			t.Errorf("%s declares no idempotency_level and has no rule in keyRequired", procedure)
		}
	})
	for procedure, required := range keyRequired {
		if !undeclared[procedure] {
			t.Errorf("%s is in keyRequired but is no RPC the clients stamp a key on", procedure)
		}
		if required && CredentialMintingProcedures[procedure] {
			t.Errorf("%s requires a key that is never memoized", procedure)
		}
	}
}

// uploadsServer counts the uploads that reach the handler.
type uploadsServer struct {
	paladindatav1connect.UnimplementedObjectServiceHandler
	uploads, completes int
}

func (s *uploadsServer) UploadObject(context.Context, *datav1.UploadObjectRequest) (*datav1.UploadObjectResponse, error) {
	s.uploads++
	return &datav1.UploadObjectResponse{}, nil
}

func (s *uploadsServer) CompleteObject(context.Context, *datav1.CompleteObjectRequest) (*datav1.Object, error) {
	s.completes++
	return &datav1.Object{}, nil
}

func TestRequireKey(t *testing.T) {
	svc := &uploadsServer{}
	client := paladindatav1connect.NewObjectServiceClient(unarytest.Client(func(s *connect.Server) {
		paladindatav1connect.RegisterObjectServiceHandler(s, svc)
	}, NewIdempotencyInterceptor(newMemStore(), IdempotencyConfig{TTL: time.Minute, RequireKey: true})))
	ctx := principalCtx(uuid.New())

	if _, err := client.UploadObject(ctx, &datav1.UploadObjectRequest{}); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("upload without a key: %v, want InvalidArgument", err)
	}
	if svc.uploads != 0 {
		t.Errorf("handler ran %d times for a refused upload", svc.uploads)
	}

	// The header or the request's own field satisfies the rule, and a repeat
	// is replayed.
	keyed := &datav1.UploadObjectRequest{IdempotencyKey: "field-key"}
	for range 2 {
		if _, err := client.UploadObject(ctx, proto.CloneOf(keyed)); err != nil {
			t.Fatalf("upload with the field set: %v", err)
		}
		if _, err := client.UploadObject(withIdempotencyKey(ctx, "header-key"), &datav1.UploadObjectRequest{}); err != nil {
			t.Fatalf("upload with the header set: %v", err)
		}
	}
	if svc.uploads != 2 {
		t.Errorf("handler ran %d times for two keys sent twice, want 2", svc.uploads)
	}

	// A repeat that changes nothing needs none.
	if _, err := client.CompleteObject(ctx, &datav1.CompleteObjectRequest{}); err != nil || svc.completes != 1 {
		t.Errorf("complete without a key: %v, ran %d times; want it served", err, svc.completes)
	}
}
