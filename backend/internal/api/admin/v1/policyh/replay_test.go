package policyh

import (
	"context"
	"errors"
	"testing"
	"time"
	"uuid"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/replay"
)

type fakeReplayer struct {
	got replay.Request
	err error
}

func (f *fakeReplayer) Run(_ context.Context, req replay.Request) (*replay.Report, error) {
	f.got = req
	if f.err != nil {
		return nil, f.err
	}
	return &replay.Report{}, nil
}

const replayBucket = "storageBackends/main/buckets/logs"

func TestReplayPolicyGates(t *testing.T) {
	t.Parallel()
	own := uuid.New()
	tenant := "tenants/" + own.String()
	platform := auth.WithPrincipal(context.Background(), &auth.Principal{Subject: "p", TenantID: own, Roles: []string{apiutil.RolePlatformAdmin}})
	without := func(refused cedar.Action) *fakeEngine {
		return &fakeEngine{authzFn: func(a cedar.Action, _ *cedar.Resource, _ *cedar.Principal) (cedar.Decision, error) {
			if a == refused {
				return cedar.DecisionDeny, nil
			}
			return cedar.DecisionAllow, nil
		}}
	}
	for name, tc := range map[string]struct {
		ctx      context.Context
		engine   *fakeEngine
		resource string
		want     connect.Code
	}{
		"own tenant":           {authedCtx(own), allowEngine(), tenant, 0},
		"own collection":       {authedCtx(own), allowEngine(), tenant + "/collections/docs", 0},
		"no principal":         {context.Background(), allowEngine(), tenant, connect.CodeUnauthenticated},
		"cannot inspect":       {authedCtx(own), without(cedar.ActionInspectPolicy), tenant, connect.CodePermissionDenied},
		"cannot read audit":    {authedCtx(own), without(cedar.ActionReadAuditLog), tenant, connect.CodePermissionDenied},
		"another tenant":       {authedCtx(own), allowEngine(), "tenants/" + uuid.New().String(), connect.CodePermissionDenied},
		"a bucket":             {authedCtx(own), allowEngine(), replayBucket, connect.CodePermissionDenied},
		"a bucket, platform":   {platform, allowEngine(), replayBucket, 0},
		"another, as platform": {platform, allowEngine(), "tenants/" + uuid.New().String(), 0},
		"a storage backend":    {platform, allowEngine(), "storageBackends/main", connect.CodeInvalidArgument},
		"no layer":             {platform, allowEngine(), "objects/x", connect.CodeInvalidArgument},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, runner := NewHandler(tc.engine, &fakeStore{}), &fakeReplayer{}
			h.SetReplayer(runner)
			_, err := h.ReplayPolicy(tc.ctx, ReplayInput{ResourceName: tc.resource})
			if tc.want == 0 {
				require.NoError(t, err)
				assert.NotEmpty(t, runner.got.Layer)
				return
			}
			wantCode(t, err, tc.want)
			assert.Empty(t, runner.got.Layer, "nothing was replayed")
		})
	}
}

func TestReplayPolicyAnswers(t *testing.T) {
	t.Parallel()
	tid := uuid.New()
	in := ReplayInput{ResourceName: "tenants/" + tid.String()}
	h, runner := NewHandler(allowEngine(), &fakeStore{}), &fakeReplayer{}

	_, err := h.ReplayPolicy(authedCtx(tid), in)
	wantCode(t, err, connect.CodeFailedPrecondition)
	require.ErrorContains(t, err, "features.authz_decision_log")

	h.SetReplayer(runner)
	_, err = h.ReplayPolicy(authedCtx(tid), in)
	require.NoError(t, err)
	assert.Equal(t, defaultReplayInterval, runner.got.To.Sub(runner.got.From))
	assert.WithinDuration(t, time.Now(), runner.got.To, time.Minute)

	bad := in
	bad.CedarPolicy = "permit("
	_, err = h.ReplayPolicy(authedCtx(tid), bad)
	wantCode(t, err, connect.CodeInvalidArgument)
	bad = in
	bad.From, bad.To = time.Now(), time.Now().Add(-time.Hour)
	_, err = h.ReplayPolicy(authedCtx(tid), bad)
	wantCode(t, err, connect.CodeInvalidArgument)

	warned := in
	warned.CedarPolicy = `permit(principal, action == Action::"NoSuchAction", resource);`
	out, err := h.ReplayPolicy(authedCtx(tid), warned)
	require.NoError(t, err)
	assert.NotEmpty(t, out.Diagnostics)

	for cause, want := range map[error]connect.Code{
		replay.ErrNoLayer: connect.CodeNotFound, replay.ErrBusy: connect.CodeResourceExhausted,
		replay.ErrTooLong: connect.CodeDeadlineExceeded, errors.New("boom"): connect.CodeInternal,
	} {
		runner.err = cause
		_, err = h.ReplayPolicy(authedCtx(tid), in)
		wantCode(t, err, want)
	}
}

func TestSourceOf(t *testing.T) {
	t.Parallel()
	c := &replay.Change{TenantID: uuid.MustParse("11111111-1111-1111-1111-111111111111"), Collection: "docs"}
	tenant := "tenants/11111111-1111-1111-1111-111111111111"
	for layer, want := range map[string]string{
		cedar.LayerBuiltin: BuiltinLayerSource, cedar.LayerTenant: tenant,
		cedar.LayerCollection: tenant + "/collections/docs", cedar.LayerBucket: replayBucket,
	} {
		s := &replay.Statement{ReplayStatement: cedar.ReplayStatement{Layer: layer}, BucketName: replayBucket}
		assert.Equal(t, want, SourceOf(c, s))
	}
}
