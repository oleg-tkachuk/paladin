package sharelink

import (
	"context"
	"errors"
	"fmt"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/limes"
	"github.com/oleg-tkachuk/limes/meter"
)

// Principals the server holds share capabilities under.
const (
	// RootSubject is the subject of every share root.
	RootSubject = "paladin:share-root"
	// LinkSubjectPrefix begins a link capability's subject; the link's id
	// follows.
	LinkSubjectPrefix = "paladin:share-link:"
	// ClientID is the client share capabilities are granted to.
	ClientID = "paladin-share"
)

// LimesStore is the slice of limes.Store share capabilities need.
type LimesStore interface {
	limes.RecordReader
	IsRevoked(ctx context.Context, id uuid.UUID) (bool, error)
}

// LimesCapabilities is Capabilities on limes: roots issued by Issuer, links
// delegated from them, revoked through Revoker and counted by Usage.
type LimesCapabilities struct {
	Issuer   *limes.Issuer
	Verifier *limes.Verifier
	Revoker  *limes.Revoker
	Store    LimesStore
	Usage    meter.RequestCounter
	// Spend charges a download's price and refunds one that was not
	// counted. Unused while Price is 0.
	Spend interface {
		Charge(ctx context.Context, req meter.ChargeRequest, onCharged func(ctx context.Context, c meter.Charged) error) (meter.ChargeReceipt, error)
		Refund(ctx context.Context, req meter.RefundRequest, onRefunded func(ctx context.Context, r meter.Refunded) error) (meter.RefundReceipt, error)
	}
	// Price is what a download charges the link's budget, every
	// ancestor's and the tenant's. 0: downloads are only counted.
	Price limes.Nanos
	// UsageReader reads a link's request count.
	UsageReader interface {
		GetUsage(ctx context.Context, capID uuid.UUID) (meter.Usage, error)
	}
	// Audience is the audience share capabilities are minted for; no
	// client ever holds one, so it matters only to the verifier.
	Audience string
	// Unit is the platform's currency: the unit of the roots' unlimited
	// budget.
	Unit string
	// ActAs scopes ctx to tenantID, as the capability store scopes its
	// calls.
	ActAs func(ctx context.Context, tenantID uuid.UUID) context.Context
}

var _ Capabilities = (*LimesCapabilities)(nil)

func (c *LimesCapabilities) principal(tenantID uuid.UUID, subject string) limes.Principal {
	return limes.Principal{TenantID: tenantID, Subject: subject, Type: limes.PrincipalTypeService}
}

// IssueRoot implements Capabilities.
func (c *LimesCapabilities) IssueRoot(ctx context.Context, tenantID uuid.UUID, ttl time.Duration) (Root, error) {
	res, err := c.Issuer.Issue(c.ActAs(ctx, tenantID), limes.IssueRequest{
		Subject:  c.principal(tenantID, RootSubject),
		IssuedBy: c.principal(tenantID, RootSubject),
		Audience: []string{c.Audience},
		Caveats: limes.Caveats{
			Ops:      []limes.Op{limes.OpGet, limes.OpShare},
			Requests: limes.RequestCeiling{Unlimited: true},
			Budget:   limes.BudgetCeiling{Unlimited: true, UnitCode: c.Unit},
			Copies:   limes.CopyQuota{Unlimited: true},
		},
		TTL:      ttl,
		ClientID: ClientID,
	})
	if err != nil {
		return Root{}, err
	}
	return Root{CapabilityID: res.Capability.ID, TenantID: tenantID, ExpiresAt: res.Capability.ExpiresAt}, nil
}

// IssueLink implements Capabilities. The root is signed again from its
// record and verified, as Delegate takes only a parent the verifier
// accepted; the root's token is never stored.
func (c *LimesCapabilities) IssueLink(ctx context.Context, root, linkID uuid.UUID, lc LinkCaveats, ttl time.Duration) (uuid.UUID, time.Time, error) {
	rootToken, err := c.Issuer.Reissue(ctx, root)
	if err != nil {
		return uuid.Nil(), time.Time{}, fmt.Errorf("sign share root %s: %w", root, err)
	}
	parent, err := c.Verifier.Verify(ctx, limes.VerifyRequest{Token: rootToken.Token, Audience: c.Audience})
	if err != nil {
		return uuid.Nil(), time.Time{}, fmt.Errorf("verify share root %s: %w", root, err)
	}
	caveats := lc.Caveats()
	caveats.Budget = parent.Capability().Caveats.Budget
	caveats.Copies = limes.CopyQuota{Max: 0}
	res, err := c.Issuer.Delegate(ctx, limes.DelegateRequest{
		Parent:   parent,
		Subject:  c.principal(rootToken.Capability.Subject.TenantID, LinkSubjectPrefix+linkID.String()),
		Caveats:  caveats,
		TTL:      ttl,
		ClientID: ClientID,
	})
	if err != nil {
		return uuid.Nil(), time.Time{}, err
	}
	if res.Capability.ExpiresAt.Before(time.Now().Add(ttl - time.Minute)) {
		// Delegate cut the link to the root's expiry: the root should have
		// been rotated first.
		_ = c.Revoke(context.WithoutCancel(ctx), res.Capability.ID, "share root too short", RootSubject)
		return uuid.Nil(), time.Time{}, fmt.Errorf("share root %s expires before the link would", root)
	}
	return res.Capability.ID, res.Capability.ExpiresAt, nil
}

// Revoke implements Capabilities. A capability revoked already is not an
// error.
func (c *LimesCapabilities) Revoke(ctx context.Context, capabilityID uuid.UUID, note, actor string) error {
	_, err := c.Revoker.Revoke(ctx, limes.RevokeRequest{CapabilityID: capabilityID, Note: note, Actor: actor})
	return err
}

// IsRevoked implements Capabilities.
func (c *LimesCapabilities) IsRevoked(ctx context.Context, capabilityID uuid.UUID) (bool, error) {
	return c.Store.IsRevoked(ctx, capabilityID)
}

// Downloads implements Capabilities: the link capability's request count.
// A capability never counted reads 0.
func (c *LimesCapabilities) Downloads(ctx context.Context, capabilityID uuid.UUID) (int64, error) {
	u, err := c.UsageReader.GetUsage(ctx, capabilityID)
	if errors.Is(err, limes.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return u.RequestCount, nil
}

// Admit implements Capabilities. The ceilings are the ones on record, read
// from the store; an expired or revoked capability is refused before it is
// counted.
func (c *LimesCapabilities) Admit(ctx context.Context, capabilityID uuid.UUID, ref string) (Admission, error) {
	rec, err := c.Store.GetRecord(ctx, capabilityID)
	if err != nil {
		return Admission{}, err
	}
	if !time.Now().Before(rec.Capability.ExpiresAt) {
		return Admission{}, limes.ErrExpired
	}
	revoked, err := c.Store.IsRevoked(ctx, capabilityID)
	if err != nil {
		return Admission{}, err
	}
	if revoked {
		return Admission{}, limes.ErrRevoked
	}
	subject, err := limes.StoredMeterSubject(ctx, c.Store, capabilityID)
	if err != nil {
		return Admission{}, err
	}
	charge, err := c.charge(ctx, subject, ref)
	if err != nil {
		return Admission{}, err
	}
	receipt, err := c.Usage.Bump(ctx, meter.BumpRequest{Subject: subject, ExternalRef: ref}, nil)
	if err != nil {
		if charge != uuid.Nil() {
			if _, rerr := c.Spend.Refund(ctx, meter.RefundRequest{ChargeID: charge, Remaining: true}, nil); rerr != nil {
				return Admission{}, errors.Join(err, fmt.Errorf("refund share download charge: %w", rerr))
			}
		}
		return Admission{}, err
	}
	return Admission{Count: receipt.RequestCount}, nil
}

// charge charges a download's price, idempotent on ref as the count is, and
// returns the charge's id: uuid.Nil when downloads are free. It runs before
// the count so a budget at its ceiling refuses the download without spending
// one of the link's; a count refused after it is refunded.
func (c *LimesCapabilities) charge(ctx context.Context, subject limes.MeterSubject, ref string) (uuid.UUID, error) {
	if c.Price <= 0 {
		return uuid.Nil(), nil
	}
	receipt, err := c.Spend.Charge(ctx, meter.ChargeRequest{
		Subject:     subject,
		Amount:      c.Price,
		Op:          limes.OpGet,
		Actor:       ClientID,
		ExternalRef: ref,
		Overrun:     meter.OverrunPolicyReject,
	}, nil)
	if err != nil {
		return uuid.Nil(), err
	}
	return receipt.ChargeID, nil
}
