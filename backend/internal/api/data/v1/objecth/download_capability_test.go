package objecth

import (
	"context"
	"testing"
	"uuid"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/limes"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth/captest"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
)

// A download URL grants a read of the object, so a capability must allow both
// presigning and that read.
func TestDownloadObjectNeedsPresignAndGet(t *testing.T) {
	for name, tc := range map[string]struct {
		ops     []limes.Op
		allowed bool
	}{
		"presign and get": {[]limes.Op{auth.OpPresign, limes.OpGet}, true},
		"get alone":       {[]limes.Op{limes.OpGet}, false},
		"presign alone":   {[]limes.Op{auth.OpPresign}, false},
	} {
		t.Run(name, func(t *testing.T) {
			h, storage, _, ctx := downloadHandler(t, statemachine.StateAvailable)
			_, err := h.DownloadObject(withOps(t, ctx, tc.ops...), "docs", "report.pdf", "", 0, "", false)
			if tc.allowed {
				if err != nil {
					t.Fatalf("DownloadObject: %v", err)
				}
				return
			}
			if connect.CodeOf(err) != connect.CodePermissionDenied || !storage.got.Path.IsZero() {
				t.Fatalf("err = %v, signed = %v; want PermissionDenied and nothing signed", err, !storage.got.Path.IsZero())
			}
		})
	}
}

func withOps(t *testing.T, ctx context.Context, ops ...limes.Op) context.Context {
	t.Helper()
	tenantID, err := auth.EffectiveTenant(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return auth.WithCapability(ctx, captest.Verified(t, limes.Capability{
		Subject: limes.Principal{TenantID: tenantID},
		Caveats: limes.Caveats{Ops: ops},
	}))
}

// A download spends the holder's budget once its URL is certain to be signed,
// and an exhausted budget gets no URL.
func TestDownloadObjectChargesTheCapabilityBudget(t *testing.T) {
	for name, tc := range map[string]struct {
		budget    limes.Nanos
		versionID string
		spent     limes.Nanos
		code      connect.Code
	}{
		"within the budget": {budget: roomyBudget, spent: chargePerRequest},
		"past the budget":   {budget: chargePerRequest / 2, code: connect.CodeResourceExhausted},
		"a refused read":    {budget: roomyBudget, versionID: "not-an-id", code: connect.CodeInvalidArgument},
	} {
		t.Run(name, func(t *testing.T) {
			h, storage, _, _ := downloadHandler(t, statemachine.StateAvailable)
			ctx, capID, usage := budgetedCtx(t, uuid.New(), tc.budget, auth.OpPresign, limes.OpGet)
			_, err := h.DownloadObject(ctx, "docs", "report.pdf", tc.versionID, 0, "", false)
			if (tc.code == 0) != (err == nil) || (err != nil && connect.CodeOf(err) != tc.code) {
				t.Fatalf("err = %v, want code %v", err, tc.code)
			}
			if signed := !storage.got.Path.IsZero(); signed != (tc.code == 0) {
				t.Errorf("signed = %v", signed)
			}
			// A capability that was never charged has no usage to read.
			got, _ := usage.GetUsage(ctx, capID)
			if got.SpentAmount != tc.spent {
				t.Errorf("spent = %v, want %v", got.SpentAmount, tc.spent)
			}
		})
	}
}
