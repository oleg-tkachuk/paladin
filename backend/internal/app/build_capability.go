package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"go.uber.org/zap"

	"github.com/oleg-tkachuk/limes"
	"github.com/oleg-tkachuk/limes/biscuit"
	"github.com/oleg-tkachuk/limes/dpop"
	"github.com/oleg-tkachuk/limes/jwks"
	"github.com/oleg-tkachuk/limes/meter"
	"github.com/oleg-tkachuk/limes/otelmetric"
	"github.com/oleg-tkachuk/limes/pgstore"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/connectshim/admin"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	capabilitypg "github.com/oleg-tkachuk/paladin/backend/internal/capability/postgres"
	"github.com/oleg-tkachuk/paladin/backend/internal/config"
	"github.com/oleg-tkachuk/paladin/backend/internal/logger"
	"github.com/oleg-tkachuk/paladin/backend/internal/metrics"
)

// CapabilityBundle is the capability subsystem: its stores, which every role
// building the shared dependencies holds, and Auth, which verifies and issues
// capabilities. Lives on SharedDeps when capability is enabled; nil
// otherwise. Callers (interceptor, admin handler, purger) pull the pieces
// they need.
type CapabilityBundle struct {
	Store limes.Store

	// CopyUsage reads the counters of Biscuit copies with limits of their own.
	CopyUsage meter.CopyUsageReader
	Usage     meter.UsageStore
	// Leases opens, reads and settles the budget leases of capabilities.
	Leases meter.Leaser
	// Budgets serves TenantBudgetService: the tenant budgets and their holds.
	Budgets admin.TenantBudgetStore
	// Lineage names a capability's ancestors, for a presented capability's
	// lease call.
	Lineage limes.RevocationLineageLookup
	// Ledger reads the charges ledger for billing, and removes its old
	// charges for the capability purger when asked to.
	Ledger *pgstore.Ledger

	// Records reads capability records with their dispositions: a tenant's
	// for List, and one for Get.
	Records limes.RecordReporter

	// Exchanges records the capability each paladin-mcp token was exchanged
	// for, under the tenant the exchange names, so that a token yields one
	// capability across every replica (ADR-0041).
	Exchanges limes.ExchangeStore

	// Replay records the DPoP proof ids every replica has accepted, so a
	// proof replayed against any of them is refused. The capability
	// purger drops the ids that have expired.
	Replay *pgstore.ReplayCache

	// Auth verifies, issues and revokes capabilities. Nil in a role that
	// does none of it (config.Builds.TokenAuth): such a role loads no
	// signing key and reads no DPoP nonce key.
	Auth *CapabilityAuth
}

// CapabilityAuth is what verifies, issues and revokes capabilities, built
// from the signing key and the DPoP nonce key by the roles that do.
type CapabilityAuth struct {
	// Revoker revokes a capability, the capabilities a selector matches or
	// a Biscuit copy, logging each and clearing this process's cache of it.
	Revoker *limes.Revoker

	Issuer *limes.Issuer
	// Delegation issues the capabilities the MCP server exchanges callers'
	// tokens for, which act for their user (ADR-0041).
	Delegation *limes.Issuer
	Verifier   *limes.Verifier
	Keys       *jwks.Static

	// Revocations is the verifier's revocation cache, which the watcher
	// keeps in step; its Stats say whether a revocation reaches this
	// replica at once (the health page's capability-revocations).
	Revocations *limes.RevocationCache

	// BulkRevocation revokes capabilities together — an OAuth grant's
	// session when it ends, a client when it is deleted — and releases
	// their holds.
	BulkRevocation *auth.BulkRevocation

	// PublicKeys is the kid → public key map exposed via the JWKS
	// endpoint: the signing key and every previous one still verified
	// (capability.previous_public_keys), fixed at boot.
	PublicKeys map[string]ed25519.PublicKey

	// IssuerName is what the bundle's Issuer mints into `iss`. Mirrors
	// cfg.Capability.IssuerName but is convenient on the bundle.
	IssuerName string

	// EphemeralKey is true when the boot path generated the keypair
	// because no `signing_key_path` was set. Logged by the caller as a
	// dev-mode warning so an operator notices on first restart.
	EphemeralKey bool
}

// ephemeralKeyEnvs are the environments where running the capability issuer
// on a generated, non-persisted signing key is acceptable — throwaway ones
// where losing every token on restart costs nothing.
//
// Everything not listed here refuses to start rather than degrade quietly.
var ephemeralKeyEnvs = map[string]bool{
	"local": true,
	"dev":   true,
	"test":  true,
	"ci":    true,
}

// BuildCapabilityBundle wires the capability subsystem from cfg.Capability
// + the SharedDeps Postgres pool. Returns nil with a nil error when the
// subsystem is disabled — callers should treat absence as "no capability
// auth path active" and fall through to JWT. With tokenAuth false it builds
// the stores alone: no signing key, no DPoP nonces, no revocation watcher.
func BuildCapabilityBundle(cfg config.Capability, deps *SharedDeps, tokenAuth bool) (*CapabilityBundle, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	if cfg.IssuerName == "" {
		return nil, errors.New("app: capability.issuer_name required when enabled")
	}

	// The key is checked before anything opens on the pool, so a missing
	// one refuses to start however the rest is configured.
	var key signingKey
	if tokenAuth {
		var err error
		if key, err = guardedCapabilityKey(cfg, deps); err != nil {
			return nil, err
		}
	}

	bundle, own, err := buildCapabilityStores(cfg, deps)
	if err != nil {
		return nil, err
	}
	if !tokenAuth {
		deps.Logger.Info("capability: stores only; this role verifies and issues no capability")
		return bundle, nil
	}
	if bundle.Auth, err = buildCapabilityAuth(cfg, deps, own, key); err != nil {
		return nil, err
	}
	return bundle, nil
}

// signingKey is the capability issuer's key, whether this process generated
// it, and the keys rotated out of signing that are still verified.
type signingKey struct {
	limes.SigningKey
	generated bool
	previous  []limes.PublicKey
}

// guardedCapabilityKey is the issuer's signing key, refusing a generated one
// outside the environments where losing every token on restart costs nothing.
func guardedCapabilityKey(cfg config.Capability, deps *SharedDeps) (signingKey, error) {
	key, generated, err := capabilityKey(cfg)
	if err != nil {
		return signingKey{}, fmt.Errorf("app: capability key: %w", err)
	}
	if generated {
		// An ephemeral key means every pod restart silently invalidates every
		// capability agents are still holding. That is fine for a laptop and
		// catastrophic anywhere else, and a startup warning is the wrong
		// mechanism: nobody reads pod logs on a green rollout.
		//
		// Allow-listed rather than deny-listed on purpose — a new environment
		// name defaults to REFUSING to start, not to shipping ephemeral keys.
		// The failure mode of guessing wrong here is asymmetric.
		if !ephemeralKeyEnvs[deps.Cfg.App.Env] {
			return signingKey{}, fmt.Errorf(
				"app: capability.enabled=true with no signing_key_path in env %q — "+
					"an ephemeral key invalidates every issued token on restart; "+
					"mount a persistent key or add %q to ephemeralKeyEnvs if this "+
					"environment is genuinely disposable",
				deps.Cfg.App.Env, deps.Cfg.App.Env)
		}
		deps.Logger.Warn(
			"capability: ephemeral signing key (no signing_key_path); restarts WILL invalidate every issued token",
			zap.String("kid", key.KeyID),
			zap.String("env", deps.Cfg.App.Env),
		)
	}
	previous, err := previousCapabilityKeys(cfg.PreviousPublicKeys)
	if err != nil {
		return signingKey{}, err
	}
	for _, p := range previous {
		deps.Logger.Info("capability: verifying, not signing, under a previous signing key",
			zap.String("kid", p.KeyID), zap.String("signing_kid", key.KeyID))
	}
	return signingKey{SigningKey: key, generated: generated, previous: previous}, nil
}

// capabilityStores is what Auth is built over: the Postgres store itself,
// which the issuers and the revocation cache take, the usage store's hold
// releaser, which a bulk revocation needs, and the DPoP replay cache.
type capabilityStores struct {
	store  *pgstore.Store
	holds  meter.MatchingReleaser
	replay *pgstore.ReplayCache
}

// buildCapabilityStores builds what reads and writes the capability tables:
// every role building the shared dependencies holds them.
func buildCapabilityStores(cfg config.Capability, deps *SharedDeps) (*CapabilityBundle, capabilityStores, error) {
	store, err := capabilitypg.New(deps.Pool)
	if err != nil {
		return nil, capabilityStores{}, fmt.Errorf("app: capability store: %w", err)
	}
	lineage, err := limes.As[limes.RevocationLineageLookup](store)
	if err != nil {
		return nil, capabilityStores{}, fmt.Errorf("app: capability store: %w", err)
	}
	records, err := capabilitypg.NewCensus(deps.Pool)
	if err != nil {
		return nil, capabilityStores{}, fmt.Errorf("app: capability records: %w", err)
	}
	replay, err := pgstore.NewReplayCache(pgstore.ReplayConfig{
		DB: deps.Pool, Logger: logger.Slog(deps.Logger, "dpop-replay"),
		EntriesPerHolder: cfg.DPoPReplay.EntriesPerHolder,
	})
	if err != nil {
		return nil, capabilityStores{}, fmt.Errorf("app: DPoP replay cache: %w", err)
	}

	// Metering decorator: Bump / Charge / Refund emit OTel
	// metrics for the runtime counters. Pure pass-through on cold
	// MeterProvider so test paths and sidecar tools don't pay for
	// instrument lookups.
	// Labelled by tenant, as every Paladin meter of tenant activity is.
	storeEvents, err := usageStoreEvents()
	if err != nil {
		return nil, capabilityStores{}, fmt.Errorf("app: capability usage store events: %w", err)
	}
	usageStore, err := capabilitypg.NewUsageStore(deps.Pool,
		capabilitypg.WithDefaultUnit(cfg.Currency),
		capabilitypg.WithLeases(cfg.BudgetLeases),
		// A call that waited long for its tenant's aggregate is logged at WARN.
		capabilitypg.WithLogger(logger.Slog(deps.Logger, "capability-usage")),
		capabilitypg.WithEvents(storeEvents))
	if err != nil {
		return nil, capabilityStores{}, fmt.Errorf("app: capability usage store: %w", err)
	}
	deps.Logger.Info("capability: usage store built",
		zap.Bool("budget_leases", cfg.BudgetLeases))
	usage, err := meteredUsage(usageStore)
	if err != nil {
		return nil, capabilityStores{}, fmt.Errorf("app: capability metering: %w", err)
	}
	parts, err := usagePartsOf(usage)
	if err != nil {
		return nil, capabilityStores{}, err
	}
	if parts.leases == nil {
		deps.Logger.Info("capability: budget leases are off; a lease call is answered leasing_disabled")
	}
	ledger, err := capabilitypg.NewLedger(deps.Pool)
	if err != nil {
		return nil, capabilityStores{}, fmt.Errorf("app: charges ledger: %w", err)
	}

	return &CapabilityBundle{
		Store:     store,
		CopyUsage: parts.copies,
		Records:   records,
		Exchanges: pgstore.ScopedExchanges(store),
		Usage:     usage,
		Leases:    parts.leases,
		Budgets:   parts.budgets,
		Lineage:   lineage,
		Ledger:    ledger,
		Replay:    replay,
	}, capabilityStores{store: store, holds: parts.holds, replay: replay}, nil
}

// buildCapabilityAuth builds what verifies, issues and revokes capabilities
// over the stores, from the signing key and the DPoP nonce key.
func buildCapabilityAuth(cfg config.Capability, deps *SharedDeps, own capabilityStores, key signingKey) (*CapabilityAuth, error) {
	store := own.store

	// The capability issuer, and the delegation issuer the MCP server
	// exchanges callers' tokens through (ADR-0041).
	issuers, err := newCapabilityIssuers(key.SigningKey, key.previous, store, pgstore.ScopedIssuance(store), cfg.IssuerName, cfg.TrustedIssuers, cfg.DefaultTTL, deps.Logger)
	if err != nil {
		return nil, err
	}

	// One cache answers for capabilities and for Biscuit copies alike. It
	// serves an answer for SyncedTTL while the watcher below listens, and
	// for TTL alone before and between its connections. The store must name
	// each answer's ancestors, so a revocation drops only what it outdates:
	// a decorator of it that forgot to forward RevocationLineage would turn
	// every revocation into a whole clear, and is refused here instead.
	// limes refuses a SyncedTTL shorter than the TTL; a deployment that
	// raised the TTL above the synced default gets the TTL for both, as it
	// had before the synced one existed, rather than a refusal to start.
	cache, err := limes.NewRevocationCache(limes.RevocationCacheConfig{
		Capabilities:   store,
		Biscuits:       store,
		TTL:            cfg.RevocationCacheTTL,
		SyncedTTL:      max(cfg.RevocationCacheSyncedTTL, cfg.RevocationCacheTTL),
		RequireLineage: true,
		// A short outage of the store is answered from the cache, each
		// stale answer logged at WARN and counted, rather than refusing
		// every capability; a revocation goes unseen for as long.
		MaxStale: cfg.RevocationCacheMaxStale,
		Logger:   logger.Slog(deps.Logger, "capability-revocation-cache"),
	})
	if err != nil {
		return nil, fmt.Errorf("app: capability revocation cache: %w", err)
	}
	// Its hits, misses, lookups, evictions and clears, and the state of the
	// revocation signal — synced, its connections, losses and
	// notifications — read when the provider collects. The registration
	// lives as long as the cache: the process.
	if _, err := otelmetric.InstrumentRevocationCache(cache); err != nil {
		return nil, fmt.Errorf("app: capability revocation cache metrics: %w", err)
	}

	// Revocations made on any replica clear this one's cache at once. The
	// watcher keeps the cache in step with its connection: it tells it when
	// it listens (a clear, then SyncedTTL) and when it stops (TTL alone, at
	// once). It holds a connection for the process lifetime, so it runs on
	// its own context, which StopWatchers cancels before the pool is closed
	// — the same arrangement as the Cedar watcher. It reconnects on its own.
	watchCtx, stopWatch := context.WithCancel(context.Background())
	// pgstore logs the watch's life through this logger: each failure with
	// its retry delay, and each time it listens again. While it does not
	// listen, revocation answers stay cached for the short TTL alone.
	watcher := capabilitypg.NewRevocationWatcher(deps.Pool,
		logger.Slog(deps.Logger, revocationWatchLoggerName), nil, cache)
	go func() { _ = watcher.Run(watchCtx) }()
	deps.RegisterWatcherStop(stopWatch)
	nonces, err := dpopNonces(cfg.DPoPNonce, deps.Cfg.App.Env, deps.Logger)
	if err != nil {
		return nil, err
	}

	// A key-bound capability must arrive with an RFC 9449 proof from its
	// key. The planes compare the procedure path only: behind a proxy they
	// cannot know the scheme and host clients address them by.
	proofs, err := dpop.NewVerifier(dpop.VerifierConfig{Replay: own.replay, MatchPathOnly: true, Nonces: nonces})
	if err != nil {
		return nil, fmt.Errorf("app: DPoP verifier: %w", err)
	}

	leeway, noLeeway := verifierLeeway(cfg.VerifierLeeway)
	verifier, err := limes.NewVerifier(limes.VerifierConfig{
		Keys:           issuers.keys,
		Revocations:    cache,
		TrustedIssuers: issuers.trusted,
		KeyIssuers:     issuers.keyIssuers,
		Leeway:         leeway,
		NoLeeway:       noLeeway,
		// Every capability is also handed out as a Biscuit its holder can
		// narrow offline (CapabilityService.IssueCapability), so every plane takes one.
		// The capability interceptor passes a copy's own limits to the usage
		// store, which counts them (limes.copy_usage).
		Biscuit: &limes.BiscuitConfig{Form: biscuit.Form(), Revocations: cache, MeterCopies: true},
		DPoP:    proofs,
		// Every refusal at WARN and every failure on the server's side at
		// ERROR, so the interceptor logs none of them again.
		Logger: logger.Slog(deps.Logger, "capability-verifier"),
		Events: verifierEvents(metrics.RecordCapabilityCall),
	})
	if err != nil {
		return nil, fmt.Errorf("app: capability verifier: %w", err)
	}

	// Every revocation the admin plane makes, logged and reported, and
	// cleared from this process's cache at once; other replicas hear of it
	// through the revocation watcher.
	revoker, err := limes.NewRevoker(limes.RevokerConfig{
		Store: store, Bulk: store, Biscuits: store, Cache: cache,
		Logger: logger.Slog(deps.Logger, "capability-revoker"),
		Events: revokerEvents(metrics.RecordCapabilityCall),
	})
	if err != nil {
		return nil, fmt.Errorf("app: capability revoker: %w", err)
	}

	return &CapabilityAuth{
		Revoker:        revoker,
		Revocations:    cache,
		BulkRevocation: &auth.BulkRevocation{Revoker: revoker, Holds: own.holds},
		Issuer:         issuers.issuer,
		Delegation:     issuers.delegation,
		Verifier:       verifier,
		Keys:           issuers.keys,
		PublicKeys:     issuers.published,
		IssuerName:     cfg.IssuerName,
		EphemeralKey:   key.generated,
	}, nil
}

// capabilityKey is the issuer's signing key: the one at signing_key_path,
// published under signing_key_kid when it names one and under the kid
// derived from the key otherwise; or, with no path, a key generated for this
// process alone, reported as generated so the caller decides whether that is
// acceptable here.
func capabilityKey(cfg config.Capability) (key limes.SigningKey, generated bool, err error) {
	if cfg.SigningKeyPath == "" {
		key, err = limes.GenerateKey()
		return key, true, err
	}
	if key, err = limes.LoadKey(cfg.SigningKeyPath); err != nil {
		return limes.SigningKey{}, false, err
	}
	if cfg.SigningKeyKID != "" {
		key.KeyID = cfg.SigningKeyKID
	}
	return key, false, nil
}

// previousCapabilityKeys loads the keys rotated out of signing, each under
// the kid it names, or the kid limes derives from it when it names none.
func previousCapabilityKeys(keys []config.CapabilityPublicKey) ([]limes.PublicKey, error) {
	out := make([]limes.PublicKey, 0, len(keys))
	for _, k := range keys {
		pub, err := limes.LoadPublicKey(k.Path)
		if err != nil {
			return nil, fmt.Errorf("app: capability.previous_public_keys: %w", err)
		}
		if k.KID != "" {
			// limes refuses, token by token, a kid outside its namespace;
			// one configured here would leave the key verifying nothing.
			if !jwks.IsKeyID(k.KID) {
				return nil, fmt.Errorf("app: capability.previous_public_keys: kid %q of %s is not a limes kid (%q and a name)", k.KID, k.Path, jwks.KeyIDPrefix)
			}
			pub.KeyID = k.KID
		}
		out = append(out, pub)
	}
	return out, nil
}

// dpopNonces builds the nonces a key-bound capability's proof must carry, or
// none when they are off. Every replica must sign with the same key, or a
// nonce one issues is refused by the next; so a missing key refuses to start,
// except where an ephemeral key is acceptable, as for the signing key.
// revocationWatchLoggerName names the logger the revocation watch logs its
// connection through.
const revocationWatchLoggerName = "capability-revocation-watch"

func dpopNonces(cfg config.DPoPNonce, env string, log *zap.Logger) (dpop.Nonces, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	key := []byte(cfg.Key)
	if len(key) == 0 {
		if !ephemeralKeyEnvs[env] {
			return nil, fmt.Errorf("app: capability.dpop_nonce.enabled with no key in env %q — "+
				"replicas with keys of their own refuse each other's nonces; set key_secret", env)
		}
		key = make([]byte, dpop.HMACNonceKeyBytes)
		if _, err := rand.Read(key); err != nil {
			return nil, fmt.Errorf("app: DPoP nonce key: %w", err)
		}
		log.Warn("capability: ephemeral DPoP nonce key (no dpop_nonce.key); only one replica can check its nonces",
			zap.String("env", env))
	}
	nonces, err := dpop.NewHMACNonces(dpop.HMACNoncesConfig{Keys: dpop.SealNonceKeys(key), Lifetime: cfg.Lifetime})
	if err != nil {
		return nil, fmt.Errorf("app: DPoP nonces: %w", err)
	}
	return nonces, nil
}

// usageParts are the usage store's optional interfaces the server calls.
type usageParts struct {
	copies  meter.CopyUsageReader   // a Biscuit copy's own counters
	holds   meter.MatchingReleaser  // the holds a bulk revocation releases
	leases  meter.Leaser            // the budget leases
	budgets admin.TenantBudgetStore // the tenant budgets with their holds
}

// usagePartsOf takes each of usageParts from usage, or refuses a usage store,
// or a decorator over one, that lacks any, naming each missing one: at
// startup, rather than on the first call that needs it. A store whose
// configuration turned leasing off (capability.budget_leases) wires no
// leaser, and a lease call is answered as leasing turned off.
func usagePartsOf(usage meter.UsageStore) (usageParts, error) {
	var p usageParts
	errParts := meter.AsAll(usage, &p.copies, &p.holds, &p.budgets)
	// A leaser only when the store's configuration leases; none otherwise.
	leases, leasing, errLeases := meter.AsOptional[meter.Leaser](usage)
	if leasing {
		p.leases = leases
	}
	if err := errors.Join(errParts, errLeases); err != nil {
		return usageParts{}, fmt.Errorf("app: capability usage store: %w", err)
	}
	return p, nil
}

// usageStoreEvents are the usage store's callbacks recorded by limes's own
// instruments, by tenant: how long each metered call waited for its tenant's
// aggregate row (limes.tenant.wait).
func usageStoreEvents() (meter.StoreEvents, error) {
	return otelmetric.NewStoreEvents(otelmetric.WithTenantAttribute())
}

// meteredUsage is store counted by limes's own instruments, by tenant: each
// charge, bump and reservation by outcome, and the amounts charged and
// refunded. Paladin counts none of them itself.
func meteredUsage(store meter.UsageStore) (meter.UsageStore, error) {
	return otelmetric.Instrument(store, otelmetric.WithTenantAttribute())
}

// verifierLeeway is capability.verifier_leeway as limes takes it. A zero
// leeway holds nbf and exp to the clock exactly, which limes reads only from
// NoLeeway: a zero Leeway alone is its default.
func verifierLeeway(configured time.Duration) (leeway time.Duration, none bool) {
	return configured, configured == 0
}
