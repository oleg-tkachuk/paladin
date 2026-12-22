package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/limes"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/bucketgate"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/presignh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/sharelinkh"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	capabilitypg "github.com/oleg-tkachuk/paladin/backend/internal/capability/postgres"
	"github.com/oleg-tkachuk/paladin/backend/internal/clientip"
	"github.com/oleg-tkachuk/paladin/backend/internal/config"
	"github.com/oleg-tkachuk/paladin/backend/internal/logger"
	"github.com/oleg-tkachuk/paladin/backend/internal/sharelink"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/tenantstate"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
)

// Event types of share links (ADR-0053).
const (
	eventShareLinkCreated   = "paladin.share_link.created"
	eventShareLinkRevoked   = "paladin.share_link.revoked"
	eventShareLinkExhausted = "paladin.share_link.exhausted"
)

// Audit actions of a redemption, which no RPC writes.
const auditShareLinkRedeemed = "ShareLinkRedeemed"

// Per-minute ceilings of a redemption: per client IP, a wrong secret
// included, and per link.
const (
	shareRedeemPerIPPerMinute   = 120
	shareRedeemPerLinkPerMinute = 600
)

// shareLinks is the share link subsystem of the api role: the Connect
// handler and the share host's redemption handler.
type shareLinks struct {
	handler  *sharelinkh.Handler
	redeemer http.Handler
	host     string
}

func shareLimits(l config.ShareLimits) sharelink.Limits {
	return sharelink.Limits{
		MaxTTL: l.MaxTTL, RootTTL: l.RootTTL, RedirectTTL: l.RedirectTTL,
		MaxRedirectTTL: l.MaxRedirectTTL, SessionWindow: l.SessionWindow,
		MinThroughput: l.MinThroughput, MaxActive: l.MaxActive,
	}
}

// sharePrice is limits.share.charge_per_download, or the per-request charge
// when it is unset.
func sharePrice(l config.ShareLimits, perRequest limes.Nanos) limes.Nanos {
	if l.ChargePerDownload != nil {
		return *l.ChargePerDownload
	}
	return perRequest
}

// buildShareLinks wires share links when features.share_links is on; nil
// when it is off. It needs the capability subsystem: every link is a
// capability.
func buildShareLinks(deps *SharedDeps, storage presignh.Storage, events worker.EventProducer) (*shareLinks, error) {
	cfg := deps.Cfg
	if !cfg.Features.ShareLinks {
		return nil, nil
	}
	if deps.Capability == nil || deps.Capability.Auth == nil {
		return nil, errors.New("app: features.share_links needs the capability subsystem")
	}
	base, err := url.Parse(cfg.Share.PublicURL)
	if err != nil || base.Host == "" {
		return nil, fmt.Errorf("app: share.public_url %q is not a base URL", cfg.Share.PublicURL)
	}
	log := deps.Logger.Named("share-links")
	repo := adapters.NewShareLinkRepo(deps.DB.Queries, deps.Pool)
	caps := &sharelink.LimesCapabilities{
		Issuer:      deps.Capability.Auth.Issuer,
		Verifier:    deps.Capability.Auth.Verifier,
		Revoker:     deps.Capability.Auth.Revoker,
		Store:       deps.Capability.Store,
		Usage:       deps.Capability.Usage,
		UsageReader: deps.Capability.Usage,
		Spend:       deps.Capability.Usage,
		Price:       sharePrice(cfg.Limits.Share, cfg.Capability.ChargePerRequestAmount),
		Audience:    auth.AudienceData,
		Unit:        cfg.Capability.Currency,
		ActAs:       auth.WithActingTenant,
	}
	svc, err := sharelink.NewService(repo, caps, shareEvents{rec: events}, shareLimits(cfg.Limits.Share), cfg.Share.PublicURL)
	if err != nil {
		return nil, fmt.Errorf("app: share links: %w", err)
	}
	tenants := tenantstate.NewReader(deps.Pool)
	keys := deps.RateLimits().Keys
	audit := deps.Repos.Audit
	redeemer := sharelink.NewRedeemer(svc, sharelink.RedeemDeps{
		Presign: sharePresigner{repo: deps.Repos.Presign, storage: storage},
		Audit: func(ctx context.Context, r sharelink.Redemption) {
			detail, _ := json.Marshal(map[string]string{"outcome": r.Outcome, "method": r.Method, "object": r.Object})
			if err := audit.Insert(ctx, admindomain.AuditEntry{
				EntryID: uuid.NewV7(), At: r.At, ActorSubject: "anonymous", ActorTenantID: r.TenantID,
				ActorAudience: "share", Action: auditShareLinkRedeemed,
				ResourceName: sharelinkh.Name(r.TenantID, r.LinkID), SourceIP: r.ClientIP,
				UserAgent: r.UserAgent, RequestJSON: detail,
			}); err != nil {
				log.Warn("share link redemption not audited", zap.String("share_link_id", r.LinkID.String()), zap.Error(err))
			}
		},
		ActAs: auth.WithActingTenant,
		TenantLive: func(ctx context.Context, tenantID uuid.UUID) (bool, error) {
			st, err := tenants.TenantState(ctx, tenantID)
			return st == auth.TenantLive, err
		},
		Allow: func(ctx context.Context, key string) bool {
			capacity := shareRedeemPerIPPerMinute
			if len(key) > 5 && key[:5] == "link:" {
				capacity = shareRedeemPerLinkPerMinute
			}
			ok, _, err := keys.Allow(ctx, "share:"+key, capacity)
			if err != nil {
				// A limiter that cannot count admits: the link's own ceiling
				// still bounds what is spent.
				log.Debug("share link rate limit not counted", zap.Error(err))
				return true
			}
			return ok
		},
		ClientIP: func(r *http.Request) netip.Addr {
			a, _ := clientip.FromContext(r.Context())
			return a
		},
		Log: log,
	})

	// A revocation anywhere cascades to the links made under the
	// capabilities it names. Redemption checks the chain too, so a missed
	// notification only delays the row's state, not the refusal.
	watchCtx, stopWatch := context.WithCancel(context.Background())
	watcher := capabilitypg.NewRevocationWatcher(deps.Pool, logger.Slog(deps.Logger, "share-links-revocations"), nil,
		&shareCascade{svc: svc, log: log, ctx: watchCtx})
	go func() { _ = watcher.Run(watchCtx) }()
	deps.RegisterWatcherStop(stopWatch)

	return &shareLinks{
		handler:  sharelinkh.NewHandler(svc, repo, deps.PolEngine),
		redeemer: redeemer,
		host:     base.Hostname(),
	}, nil
}

// mount serves the share host: a pattern with a host takes precedence over
// the API's, and ServeMux matches it against the request's host without its
// port, so the pattern holds the hostname alone. On the share host nothing
// but a link is served.
func (s *shareLinks) mount(mux *http.ServeMux) {
	mux.Handle(s.host+"/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.URL.Path) > len(sharelink.PathPrefix) && r.URL.Path[:len(sharelink.PathPrefix)] == sharelink.PathPrefix {
			s.redeemer.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
	}))
}

// sharePresigner signs a redemption's GET where the object's bytes are.
type sharePresigner struct {
	repo    presignh.Repository
	storage presignh.Storage
}

// PresignGet signs get.StorageKey, the key of the version the link pinned
// or the object's current one, where the object's bytes are placed.
func (p sharePresigner) PresignGet(ctx context.Context, get sharelink.PresignedGet) (string, error) {
	obj, err := p.repo.LookupObject(ctx, get.TenantID, get.Collection, get.ObjectID)
	if err != nil {
		return "", err
	}
	if obj.Stored == nil {
		return "", errors.New("object has no stored bytes")
	}
	at, err := obj.Stored.At(get.TenantID, get.Collection, obj.Key, get.StorageKey, bucketgate.Read)
	if err != nil {
		return "", err
	}
	u, _, _, err := p.storage.PresignGet(ctx, objecth.PresignGetArgs{
		BackendID: at.BackendID, Bucket: at.Bucket, Path: at.Path, TTL: get.TTL, ContentDisposition: get.Disposition,
	})
	return u, err
}

// shareEvents records share link events on the outbox.
type shareEvents struct{ rec worker.EventProducer }

func (e shareEvents) record(ctx context.Context, tx pgx.Tx, typ string, l sharelink.Link) error {
	return e.rec.RecordTx(ctx, tx, l.TenantID.String(), worker.Event{
		Type: typ, At: time.Now().UTC(), TenantID: l.TenantID.String(),
		ResourceName: sharelinkh.Name(l.TenantID, l.ID), ActorSubject: l.CreatedBy,
		Payload: map[string]any{
			"object":        l.Collection + "/" + l.ObjectKey,
			"expire_time":   l.ExpiresAt.Format(time.RFC3339),
			"max_downloads": l.MaxDownloads,
			"revoke_reason": l.RevokeReason,
		},
	})
}

func (e shareEvents) Created(ctx context.Context, tx pgx.Tx, l sharelink.Link) error {
	return e.record(ctx, tx, eventShareLinkCreated, l)
}

func (e shareEvents) Revoked(ctx context.Context, tx pgx.Tx, l sharelink.Link) error {
	return e.record(ctx, tx, eventShareLinkRevoked, l)
}

func (e shareEvents) Exhausted(ctx context.Context, tx pgx.Tx, l sharelink.Link) error {
	return e.record(ctx, tx, eventShareLinkExhausted, l)
}

// shareCascade is a revocation "cache" the watcher clears: what it drops is
// the links under the capabilities revoked.
type shareCascade struct {
	svc *sharelink.Service
	log *zap.Logger
	ctx context.Context
}

// Clear is a revocation that named nothing: redemption checks each link's
// chain, so there is nothing to do here.
func (c *shareCascade) Clear() {}

// ClearRevoked revokes the links made under, or from, ids.
func (c *shareCascade) ClearRevoked(ids ...uuid.UUID) {
	go func() {
		ctx, cancel := context.WithTimeout(c.ctx, time.Minute)
		defer cancel()
		n, err := c.svc.Cascade(ctx, ids, auth.WithActingTenant)
		if err != nil {
			c.log.Warn("share links not all revoked with their parent", zap.Int("revoked", n), zap.Error(err))
			return
		}
		if n > 0 {
			c.log.Info("share links revoked with their parent", zap.Int("revoked", n))
		}
	}()
}
