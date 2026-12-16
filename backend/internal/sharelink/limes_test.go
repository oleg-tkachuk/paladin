package sharelink

import (
	"context"
	"errors"
	"testing"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/limes"
	"github.com/oleg-tkachuk/limes/memstore"
)

// limesRig is LimesCapabilities over limes' in-memory stores, with a root
// and a link recorded under it.
type limesRig struct {
	caps       *LimesCapabilities
	usage      *memstore.UsageStore
	root, link uuid.UUID
}

func newLimesRig(t *testing.T, budget string, downloads int64, price string) *limesRig {
	t.Helper()
	records, err := memstore.NewStore(memstore.StoreConfig{})
	if err != nil {
		t.Fatal(err)
	}
	usage, err := memstore.NewUsageStore(memstore.UsageStoreConfig{Records: records})
	if err != nil {
		t.Fatal(err)
	}
	tenant := uuid.NewV7()
	now := time.Now()
	ceiling := limes.BudgetCeiling{Max: limes.MustParseAmount(budget), UnitCode: "USD"}
	insert := func(parent uuid.UUID, subject string, requests limes.RequestCeiling) uuid.UUID {
		c := limes.Capability{
			ID: uuid.NewV7(), IssuedAt: now, ExpiresAt: now.Add(time.Hour), ParentID: parent,
			Subject: limes.Principal{Type: limes.PrincipalTypeAgent, TenantID: tenant, Subject: subject},
			Caveats: limes.Caveats{Ops: []limes.Op{limes.OpGet}, Requests: requests, Budget: ceiling},
		}
		if err := records.Insert(context.Background(), limes.InsertRequest{
			Capability: c, IssuedBy: limes.Principal{Subject: "test"},
		}); err != nil {
			t.Fatal(err)
		}
		return c.ID
	}
	r := &limesRig{usage: usage}
	r.root = insert(uuid.Nil(), RootSubject, limes.RequestCeiling{Unlimited: true})
	r.link = insert(r.root, LinkSubjectPrefix+"x", limes.RequestCeiling{Max: downloads})
	r.caps = &LimesCapabilities{
		Store: records, Usage: usage, UsageReader: usage, Spend: usage,
		Price: limes.MustParseAmount(price),
	}
	return r
}

func (r *limesRig) spent(t *testing.T, id uuid.UUID) limes.Nanos {
	t.Helper()
	u, err := r.usage.GetUsage(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return u.SpentAmount
}

func TestAdmitChargesTheBudgetOncePerSession(t *testing.T) {
	r := newLimesRig(t, "1", 5, "0.4")
	ctx := context.Background()
	for _, ref := range []string{"a", "a", "b"} {
		if _, err := r.caps.Admit(ctx, r.link, ref); err != nil {
			t.Fatalf("admit %s: %v", ref, err)
		}
	}
	if got, want := r.spent(t, r.root), limes.MustParseAmount("0.8"); got != want {
		t.Fatalf("root spent %s, want %s: a session resumed is not charged again", got, want)
	}
	_, err := r.caps.Admit(ctx, r.link, "c")
	if !errors.Is(err, limes.ErrBudgetExceeded) {
		t.Fatalf("admit past the budget: %v, want ErrBudgetExceeded", err)
	}
	if n, _ := r.caps.Downloads(ctx, r.link); n != 2 {
		t.Fatalf("downloads %d after a refused charge, want 2: the budget refuses before the count", n)
	}
}

func TestAdmitRefundsADownloadNotCounted(t *testing.T) {
	r := newLimesRig(t, "10", 1, "1")
	ctx := context.Background()
	if _, err := r.caps.Admit(ctx, r.link, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.caps.Admit(ctx, r.link, "b"); !errors.Is(err, limes.ErrRequestLimitExceeded) {
		t.Fatalf("second download of a one-download link: %v", err)
	}
	if got, want := r.spent(t, r.root), limes.MustParseAmount("1"); got != want {
		t.Fatalf("root spent %s, want %s: the refused download is refunded", got, want)
	}
}

func TestAdmitWithoutAPriceOnlyCounts(t *testing.T) {
	r := newLimesRig(t, "1", 5, "0")
	r.caps.Spend = nil
	adm, err := r.caps.Admit(context.Background(), r.link, "a")
	if err != nil || adm.Count != 1 {
		t.Fatalf("admit: %+v, %v", adm, err)
	}
}
