package cedar

import (
	"context"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type spyRecorder struct{ got []*RecordedDecision }

func (s *spyRecorder) RecordDecision(d *RecordedDecision) { s.got = append(s.got, d) }

func TestRecorderIsToldWhatWasDecided(t *testing.T) {
	t.Parallel()
	tid := uuid.New()
	p := &Principal{Subject: "u@acme", TenantID: tid, Roles: []string{"tenant.user"}, OAuthClientID: "client"}
	r := &Resource{TenantID: tid, Collection: "docs", Key: "k"}

	for name, tc := range map[string]struct {
		policy           string
		allowed, errored bool
	}{
		"allow": {policy: `permit(principal, action, resource);`, allowed: true},
		"deny":  {policy: `forbid(principal, action, resource);`},
		"error": {policy: `permit(principal, action, resource); permit(principal, action, resource) when { resource.nope == 1 };`, errored: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, spy := NewEngine(fakeStore{text: tc.policy}, time.Minute), &spyRecorder{}
			e.SetRecorder(spy)
			decision, err := e.IsAuthorized(context.Background(), p, ActionGetObject, r, RequestContext{})
			require.NoError(t, err)
			assert.Equal(t, tc.allowed, decision == DecisionAllow)

			require.Len(t, spy.got, 1)
			got := spy.got[0]
			assert.Equal(t, tc.allowed, got.Allowed)
			assert.Equal(t, tc.errored, got.Errored)
			assert.Equal(t, *p, got.Request.Principal)
			assert.Equal(t, *r, got.Request.Resource)
			assert.Equal(t, ActionGetObject, got.Request.Action)
			assert.Equal(t, "client", got.Request.Context.OAuthClientID, "with what the engine filled in")
			assert.False(t, got.Request.Context.Now.IsZero())
			assert.Equal(t, recordedPolicyHash([]byte(tc.policy)), got.PolicyHash)
		})
	}
}

func TestRecorderIsNotTold(t *testing.T) {
	t.Parallel()
	e, spy := NewEngine(fakeStore{text: `permit(principal, action, resource);`}, time.Minute), &spyRecorder{}
	e.SetRecorder(spy)
	tid := uuid.New()
	p := &Principal{Subject: "u@acme", TenantID: tid}

	_, err := e.IsAuthorized(WithoutRecording(context.Background()), p, ActionGetObject, &Resource{TenantID: tid, Collection: "docs"}, RequestContext{})
	require.NoError(t, err)
	_, err = e.IsAuthorized(context.Background(), p, ActionGetObject, &Resource{}, RequestContext{})
	require.NoError(t, err)
	assert.Empty(t, spy.got, "of a marked check, or one on no tenant's resource")
}
