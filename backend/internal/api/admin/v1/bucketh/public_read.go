package bucketh

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"connectrpc.com/connect/v2"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	"github.com/oleg-tkachuk/paladin/backend/internal/publicread"
	"github.com/oleg-tkachuk/paladin/backend/internal/rpcerr"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/features"
	commonv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"
)

func init() {
	apiutil.RegisterError(features.ErrUnsupported, connect.CodeFailedPrecondition,
		commonv1.ErrorReason_ERROR_REASON_BACKEND_FEATURE_UNSUPPORTED)
}

// BackendReader reads a storage backend with its probed features. A public
// bucket is created only where the probe found anonymous reads enforced.
type BackendReader interface {
	Get(ctx context.Context, backendID string) (admindomain.StorageBackend, error)
}

// SetBackends wires the backend reader. Without one, no public bucket can be
// created: nothing shows the backend can serve it.
func (h *Handler) SetBackends(r BackendReader) { h.backends = r }

// publicBaseURLSchemes are the schemes a CDN address may use.
var publicBaseURLSchemes = map[string]bool{"https": true, "http": true}

// checkPublicBucket admits a bucket's public settings (ADR-0027). A private
// bucket may carry none of them; a public one must be provisioned by Paladin,
// which sets its policy, list only passive content types, be allowed by the
// ConfigurePublicRead action, and sit on a backend whose probe found
// anonymous reads enforced and which does not encrypt with SSE-KMS.
func (h *Handler) checkPublicBucket(ctx context.Context, in CreateBucketInput) error {
	b := in.Bucket
	if !b.PublicRead {
		if b.PublicBaseURL != "" {
			return publicread.Rulef("public_base_url is for a public bucket")
		}
		return nil
	}
	if err := checkPublicRequest(in); err != nil {
		return err
	}
	if err := h.authorize(ctx, cedar.ActionConfigurePublicRead, b.BackendID, b.BucketName, b.OwnerTenantID); err != nil {
		return err
	}
	return h.checkPublicBackend(ctx, b.BackendID)
}

// checkPublicRequest admits what a request for a public bucket says of it:
// Paladin provisions it, it lists only passive content types, and its CDN
// address is one a prefix of every object's URL can be.
func checkPublicRequest(in CreateBucketInput) error {
	if !in.ProvisionOnBackend {
		return publicread.Rulef(
			"a public bucket must be created with provision_on_backend: Paladin sets the policy that makes it public")
	}
	if err := publicread.CheckAllowedTypes(in.Bucket.Constraints.AllowedContentTypes); err != nil {
		return err
	}
	if err := checkPublicBaseURL(in.Bucket.PublicBaseURL); err != nil {
		return connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	return nil
}

// checkPublicBackend admits a backend that can serve a public bucket: one
// whose probe found anonymous reads enforced, and that does not encrypt with
// SSE-KMS.
func (h *Handler) checkPublicBackend(ctx context.Context, backendID string) error {
	if h.backends == nil {
		return fmt.Errorf("%w: the backend's features cannot be read here", features.ErrUnsupported)
	}
	backend, err := h.backends.Get(ctx, backendID)
	switch {
	case errors.Is(err, admindomain.ErrNotFound):
		return rpcerr.WithReason(connect.Errorf(connect.CodeFailedPrecondition, "backend %q does not exist", backendID), commonv1.ErrorReason_ERROR_REASON_BACKEND_NOT_FOUND)
	case err != nil:
		return err
	}
	if got := features.SupportOf(backend.Features, features.AnonymousReadPolicy); got != features.Supported {
		return fmt.Errorf(
			"%w: backend %q: %s is %s; a public bucket needs it supported — run TestBackend to probe it",
			features.ErrUnsupported, backendID, features.AnonymousReadPolicy, got)
	}
	// An unsigned GET cannot read an SSE-KMS object: the store needs the
	// caller's kms:Decrypt.
	if backend.SSE.Type == admindomain.SSETypeKMS {
		return fmt.Errorf(
			"%w: backend %q encrypts with SSE-KMS, and an unsigned GET cannot decrypt",
			features.ErrUnsupported, backendID)
	}
	return nil
}

// checkPublicBaseURL admits an empty base URL (the backend's public endpoint
// serves the bucket) or an absolute http(s) URL with a host and nothing a
// prefix of every object's URL cannot carry.
func checkPublicBaseURL(raw string) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("public_base_url: %w", err)
	}
	if !publicBaseURLSchemes[u.Scheme] || u.Host == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || strings.HasSuffix(raw, "/") {
		return fmt.Errorf("public_base_url %q must be an http(s) URL with a host, no credentials, query, fragment or trailing slash", raw)
	}
	return nil
}

// refuseLifecycleOnPublic: an expiration moves objects to the trash, which
// leaves a public object's bytes served (ADR-0027). A noncurrent expiration
// deletes versions with their bytes, which serves nothing, so it is taken.
func refuseLifecycleOnPublic(b admindomain.Bucket, rules []admindomain.LifecycleRule) error {
	if !b.PublicRead {
		return nil
	}
	for _, r := range rules {
		if r.NoncurrentExpiration == nil {
			return publicread.Rulef(
				"a public bucket takes no lifecycle rules but noncurrent_expiration: the others move objects to the trash, where their bytes stay public")
		}
	}
	return nil
}
