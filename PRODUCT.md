# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

## Users

**Primary: the platform engineer who operates Paladin.** They deploy it on
Kubernetes, connect storage backends, and run tenants, buckets, policies,
credentials and quotas for the teams and applications that store data through
it. They come to the console to do three kinds of work:

- **Change something**: create a tenant, bind a bucket, edit a policy, issue or
  revoke a credential, start a migration.
- **Answer a question**: who may do this, who changed that, what is this tenant
  spending, where do its objects land.
- **Trace a failure**: a refused request, an unhealthy backend, a stuck
  operation, an undelivered event.

**Secondary: people inside a tenant** who sign in to work with their own
collections, objects, share links and capabilities.

Applications and AI agents are callers too, through the SDKs and MCP. They do
not use the console, but the engineer manages their access in it.

## Product Purpose

Paladin is a multi-tenant control plane for S3-compatible object storage.
Applications hold a Paladin credential scoped to a tenant instead of storage
credentials; Paladin checks each request against the tenant's Cedar policies,
resolves the backend and bucket, meters usage against quotas, and writes an
audit trail.

The console succeeds when the engineer can see the state of the system, make a
change knowing what it will affect, and find out why something was refused or
failed, without going to the database or the logs.

## Positioning

**Guards every byte. Never touches one.** Paladin decides, meters and records
access to object storage without proxying it: object bytes move directly
between the client and the backend over presigned URLs that Paladin signs.

Capabilities are part of the same claim: short-lived, budgeted, individually
revocable credentials that let an AI agent or a sub-agent reach storage, and
that can be narrowed but never widened when delegated.

## Operating Context

- Self-hosted on Kubernetes with two Helm charts, one for the backend roles and
  one for the console, beside the engineer's own PostgreSQL and object store
  (SeaweedFS, MinIO, Garage or AWS S3).
- The console has two spaces (ADR-0033): the **platform**, which is every
  tenant, backend and bucket, and one **tenant's workspace** under
  `/tenants/{tenant}/`. The space comes from the URL and is always shown.
- A tenant's workspace is grouped as Overview, Collections, Storage, Access,
  Activity and Limits.
- Work started in the console can outlive the page: migrations, batch
  operations and purges run in the background and report back.
- The same operations are available over the Connect API, the Go and Python SDKs
  and MCP, so a change on screen may have been made by another caller.

## Capabilities and Constraints

**What the console covers:** tenants, users, storage backends, buckets,
collections, objects and versions, upload, trash, replication, lifecycle, object
lock, Cedar policy editing with simulation and replay, capabilities, M2M tokens,
share links, OAuth applications, event subscriptions, audit and history, quotas,
budgets, billing, statistics, health, topology and MCP inspection.

**Technical constraints:**

- The production build is a static export served by a small Go server
  (ADR-0049). No Node runs in the image, so there is no server rendering.
- The browser holds no token (ADR-0048). Calls go to the session role on the
  console's own origin.
- The Content-Security-Policy starts at `default-src 'self'` and opens only what
  the console needs, such as the storage origins used for direct uploads.
- What a user may do is decided by policy on the server. The console reflects
  that decision and never replaces it.

**Terminology:**

- *Trash* is the recoverable delete, *purge* the permanent one. Tenants and
  objects go to a trash; backends, buckets and collections have none, and their
  delete is immediate ([deletion-semantics.md](docs/deletion-semantics.md)).
- *Changed elsewhere* is a write refused on a stale resource version.
- *Tenant*, *backend*, *bucket*, *collection*, *object*, *capability*, *policy*,
  *quota* and *budget* each name one thing. Do not swap in synonyms.

**Out of scope:** human sign-in stays Paladin's own minimal IAM. There is no
external identity provider and no self-service password reset.

## Brand Commitments

- **Name:** Paladin.
- **Line:** "Guards every byte. Never touches one."
- **Voice:** [docs/console-voice.md](docs/console-voice.md) is binding. Say what
  happened and to what, in sentence case; a failure gives its reason and the next
  step; no exclamation marks, no "please", no apology. Confirm a change where it
  was made.
- **Themes:** the user's choice of theme stays: Match system, Light, Dark, Dusk,
  Navy, Graphite and Bordeaux. New work has to hold in every palette, not only
  the default one.
- **Works without internet access:** fonts, icons and every other asset ship
  inside the build. No external CDN and no fetch from a font service.

Everything else about the console's current look is its present state, not a
commitment.

## Evidence on Hand

- The running console: `frontend/src/app/` (routes) and
  `frontend/src/components/` (shared UI).
- Social preview artwork: `docs/assets/social-preview.svg` and its PNG exports.
- Console icon: `frontend/src/app/favicon.ico`.
- Architecture and decisions: `ARCHITECTURE.md`, `docs/adr/`,
  `docs/security-model.md`.

The repository holds no customer names, testimonials, case studies, usage figures
or published performance benchmarks. Do not invent any.

## Product Principles

1. **Built for the operator first.** When the platform engineer's needs and a
   tenant user's conflict, the engineer's win; the tenant's workspace still has
   to stand on its own.
2. **Show the consequence before the action.** Every delete, purge and restore is
   confirmed, and the confirmation says what will be affected and whether it can
   be undone.
3. **Every refusal and failure explains itself.** Name what was refused or
   failed, why, and what to do next.
4. **Always say where you are.** Platform or tenant, and which one, is never left
   to be inferred.
5. **Never imply that Paladin carries the data.** Uploads, downloads and diagrams
   show bytes going directly to storage.

## Accessibility & Inclusion

No standard has been adopted as a product commitment. The current state, enforced
by `frontend/src/app/themeContrast.test.ts` in every palette: 4.5:1 contrast for
text and 3:1 for the focus indicator, the WCAG 2.x AA thresholds.
