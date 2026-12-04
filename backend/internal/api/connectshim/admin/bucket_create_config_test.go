package admin

import (
	"context"
	"strings"
	"testing"
	"uuid"

	"connectrpc.com/connect/v2"

	pb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1"
	"github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1/paladinadminv1connect"
)

// CreateBucket wrote none of a bucket's versioning, object lock, lifecycle
// rules or replication, and said nothing: a bucket asked for with versioning
// was created without it. Each has its own RPC, with its own authorization
// and preconditions, so a create that sets one is refused, naming that RPC.
func TestCreateBucketRefusesConfigItCannotWrite(t *testing.T) {
	for name, tc := range map[string]struct {
		bucket *pb.Bucket
		rpc    string
	}{
		"versioning": {&pb.Bucket{Versioning: &pb.BucketVersioning{Enabled: true}},
			paladinadminv1connect.BucketServiceSetVersioningProcedure},
		"object lock": {&pb.Bucket{ObjectLock: &pb.ObjectLockConfig{Enabled: true}},
			paladinadminv1connect.BucketServiceSetObjectLockProcedure},
		"lifecycle rules": {&pb.Bucket{LifecycleRules: []*pb.LifecycleRule{{}}},
			paladinadminv1connect.BucketServiceSetLifecycleRulesProcedure},
		"replication": {&pb.Bucket{Replication: &pb.BucketReplication{Enabled: true}},
			paladinadminv1connect.BucketServiceSetReplicationProcedure},
	} {
		t.Run(name, func(t *testing.T) {
			h := &recordingBucketCreate{}
			tc.bucket.OwnerTenantId = uuid.New().String()
			_, err := (&BucketServer{H: h}).CreateBucket(context.Background(), &pb.CreateBucketRequest{
				Parent: "storageBackends/primary", BucketId: "b1", Bucket: tc.bucket,
			})
			if connect.CodeOf(err) != connect.CodeInvalidArgument {
				t.Fatalf("code = %v (%v), want invalid_argument", connect.CodeOf(err), err)
			}
			if !strings.Contains(err.Error(), tc.rpc) {
				t.Errorf("error %q does not name %s", err, tc.rpc)
			}
			if h.in.Bucket.BucketName != "" {
				t.Error("the refused bucket reached the handler")
			}
		})
	}
}

// Left at their zero values — an empty message or an empty list, as the
// console sends lifecycle_rules — they ask for nothing, and the create goes on.
func TestCreateBucketAcceptsUnsetConfig(t *testing.T) {
	h := &recordingBucketCreate{}
	_, err := (&BucketServer{H: h}).CreateBucket(context.Background(), &pb.CreateBucketRequest{
		Parent: "storageBackends/primary", BucketId: "b1",
		Bucket: &pb.Bucket{
			OwnerTenantId:  uuid.New().String(),
			Versioning:     &pb.BucketVersioning{},
			ObjectLock:     &pb.ObjectLockConfig{},
			LifecycleRules: []*pb.LifecycleRule{},
			Replication:    &pb.BucketReplication{},
		},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if h.in.Bucket.BucketName == "" {
		t.Error("the create did not reach the handler")
	}
}
