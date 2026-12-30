//go:build integration

package integration

// The share-link criteria (specs/005) only the assembled plane can show: a
// second replica, the real policy engine, the real capability store and the
// store's own check of a presigned URL's age.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
	"uuid"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/oleg-tkachuk/limes"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/config"
	"github.com/oleg-tkachuk/paladin/backend/internal/sharelink"
	pbdata "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1"
)

// auditedRedemption is the audit action of a redemption.
const auditedRedemption = "ShareLinkRedeemed"

// refusalPoll is how often a test looks for a URL to stop being served.
const refusalPoll = 200 * time.Millisecond

// linkCapability is the capability the link's downloads are counted on.
func (p *sharePlane) linkCapability(t *testing.T, link *pbdata.ShareLink) uuid.UUID {
	t.Helper()
	name := link.GetName()
	var id uuid.UUID
	if err := p.pool.QueryRow(context.Background(), `SELECT capability_id FROM share_links WHERE id = $1`,
		uuid.MustParse(name[strings.LastIndex(name, "/")+1:])).Scan(&id); err != nil {
		t.Fatalf("read the link's capability: %v", err)
	}
	return id
}

// usage is what a capability was charged: its requests and its spend.
func (p *sharePlane) usage(t *testing.T, capability uuid.UUID) (requests int64, spent limes.Nanos) {
	t.Helper()
	u, err := p.deps.Capability.Usage.GetUsage(auth.WithActingTenant(context.Background(), p.tenant), capability)
	if err != nil {
		t.Fatalf("read usage: %v", err)
	}
	return u.RequestCount, u.SpentAmount
}

// A link revoked on one replica answers 410 on another's very next
// redemption, and on the one that revoked it.
func TestARevokedLinkIsGoneOnEveryReplicaAtOnce(t *testing.T) {
	p := newSharePlane(t, nil)
	other := p.replica(t)
	link, path := p.create(t, shareVersionedDownloads)
	if r := other.redeem(t, path); r.status != http.StatusFound {
		t.Fatalf("redeem on the other replica: %d, want 302", r.status)
	}
	if _, err := p.links.RevokeShareLink(p.call(context.Background()), &pbdata.RevokeShareLinkRequest{Name: link.GetName()}); err != nil {
		t.Fatalf("RevokeShareLink: %v", err)
	}
	for name, replica := range map[string]*sharePlane{"other": other, "revoking": p} {
		if r := replica.redeem(t, path); r.status != http.StatusGone {
			t.Errorf("the %s replica answered %d after the revocation, want 410", name, r.status)
		}
	}
}

// Without versioning an object's bytes are replaced and deleted in place, so
// either leaves its links nothing to serve.
func TestShareLinksOnAnUnversionedObjectAreOrphaned(t *testing.T) {
	p := newSharePlane(t, nil)
	for name, change := range map[string]func(*testing.T, *pbdata.Object){
		"an overwrite": func(t *testing.T, _ *pbdata.Object) {
			t.Helper()
			body := []byte("the replacement")
			up, err := p.signUpload(body, true)
			if err != nil {
				t.Fatalf("UploadObject: %v", err)
			}
			p.put(t, up, body)
			if _, err := p.completeUpload(up); err != nil {
				t.Fatalf("CompleteObject: %v", err)
			}
		},
		"a delete": func(t *testing.T, obj *pbdata.Object) {
			t.Helper()
			if _, err := p.objects.DeleteObject(p.call(context.Background()), &pbdata.DeleteObjectRequest{
				Name: obj.GetName(), ResourceVersion: p.current(t, obj.GetName()).GetResourceVersion(),
			}); err != nil {
				t.Fatalf("DeleteObject: %v", err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			obj := p.upload(t, []byte("the shared bytes"))
			link, path := p.createOn(t, obj.GetName(), shareVersionedDownloads)
			if r := p.redeem(t, path); r.status != http.StatusFound {
				t.Fatalf("before %s: %d, want 302", name, r.status)
			}
			change(t, obj)
			p.wantOrphaned(t, name, link.GetName())
			if r := p.redeem(t, path); r.status != http.StatusGone {
				t.Errorf("after %s the link answered %d, want 410", name, r.status)
			}
			// The next case starts from no object at the key.
			if _, err := p.pool.Exec(context.Background(), `DELETE FROM objects WHERE tenant_id = $1 AND path = $2`,
				p.tenant, shareVersionedKey); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// rangeOf GETs byteRange of rawURL, as the Range header writes one, and
// returns the status and the bytes.
func rangeOf(t *testing.T, rawURL, byteRange string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, rawURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Range", "bytes="+byteRange)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET range %s: %v", byteRange, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read range %s: %v", byteRange, err)
	}
	return resp.StatusCode, body
}

// A download cut off, whose presigned URL then expired, resumes with Range
// through the share URL in its session and is charged once. The accounting
// does not read the object's size, so a small one stands in for the 2 GB.
func TestADownloadResumedPastItsURLIsChargedOnce(t *testing.T) {
	const (
		redirectTTL = 5 * time.Second
		// expiryWait is well past redirectTTL, for a slow store.
		expiryWait = 30 * time.Second
	)
	p := newSharePlane(t, func(c *config.Config) { c.Limits.Share.RedirectTTL = redirectTTL })
	link, path := p.create(t, 1)

	ask := func(method string, cookies []*http.Cookie) (location string, session []*http.Cookie) {
		t.Helper()
		req, err := http.NewRequestWithContext(context.Background(), method, p.srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = shareHost
		for _, c := range cookies {
			req.AddCookie(c)
		}
		resp, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusFound {
			t.Fatalf("%s the link: %d, want 302", method, resp.StatusCode)
		}
		return resp.Header.Get("Location"), resp.Cookies()
	}
	firstURL, session := ask(http.MethodPost, nil)
	status, head := rangeOf(t, firstURL, "0-9")
	if status != http.StatusPartialContent {
		t.Fatalf("the first part: %d, want 206", status)
	}
	for deadline := time.Now().Add(expiryWait); status != http.StatusForbidden; {
		if time.Now().After(deadline) {
			t.Fatalf("the presigned URL still answers %d after %s", status, expiryWait)
		}
		time.Sleep(refusalPoll)
		status, _ = rangeOf(t, firstURL, "0-9")
	}

	resumedURL, _ := ask(http.MethodGet, session)
	status, tail := rangeOf(t, resumedURL, "10-")
	if status != http.StatusPartialContent || !bytes.Equal(append(head, tail...), p.body) {
		t.Fatalf("the rest: %d, %d bytes in all; want 206 and the %d stored", status, len(head)+len(tail), len(p.body))
	}
	if got := p.get(t, link.GetName()).GetDownloads(); got != 1 {
		t.Errorf("%d downloads charged, want 1", got)
	}
}

// A policy's forbid on CreateShareLink refuses the link, whoever asks.
func TestAPolicyForbidsAShareLink(t *testing.T) {
	p := newSharePlane(t, nil)
	if _, err := p.pool.Exec(context.Background(), `UPDATE tenants SET inherited_cedar_policy = $2 WHERE id = $1`, p.tenant,
		`forbid(principal, action == Action::"CreateShareLink", resource);`); err != nil {
		t.Fatal(err)
	}
	_, err := p.links.CreateShareLink(withIdempotencyKey(p.call(context.Background()), uuid.NewV7().String()), &pbdata.CreateShareLinkRequest{
		Object: p.object, Ttl: durationpb.New(time.Hour),
		DownloadCeiling: &pbdata.CreateShareLinkRequest_MaxDownloads{MaxDownloads: 1},
	})
	if connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("CreateShareLink = %v, want PERMISSION_DENIED", err)
	}
	var links int
	if err := p.pool.QueryRow(context.Background(), `SELECT count(*) FROM share_links`).Scan(&links); err != nil {
		t.Fatal(err)
	}
	if links != 0 {
		t.Errorf("%d links on record after the refusal", links)
	}
}

// A link outlives the expiry of the capability it was made under and never
// charges it; the revocation of that capability's ancestor ends it.
func TestALinkAndTheCapabilityItWasMadeUnder(t *testing.T) {
	p := newSharePlane(t, nil)
	ctx := auth.WithActingTenant(context.Background(), p.tenant)
	capabilities := p.deps.Capability.Auth
	caveats := limes.Caveats{
		Ops: []limes.Op{limes.OpGet, limes.OpShare}, Requests: limes.RequestCeiling{Unlimited: true},
		Budget: limes.BudgetCeiling{Unlimited: true, UnitCode: p.cfg.Capability.Currency},
		Copies: limes.CopyQuota{Max: 1},
	}
	agent := limes.Principal{Type: limes.PrincipalTypeAgent, TenantID: p.tenant, Subject: "agent"}
	parent, err := capabilities.Issuer.Issue(ctx, limes.IssueRequest{
		Subject: agent, IssuedBy: limes.Principal{Type: limes.PrincipalTypeUser, TenantID: p.tenant, Subject: "test"},
		Audience: []string{auth.TokenPlaneData}, Caveats: caveats, ClientID: "test", TTL: 2 * time.Hour,
	})
	if err != nil {
		t.Fatalf("issue the ancestor: %v", err)
	}
	verified, err := capabilities.Verifier.Verify(ctx, limes.VerifyRequest{Token: parent.Token, Audience: auth.TokenPlaneData})
	if err != nil {
		t.Fatalf("verify the ancestor: %v", err)
	}
	caveats.Copies = limes.CopyQuota{}
	child, err := capabilities.Issuer.Delegate(ctx, limes.DelegateRequest{
		Parent: verified, Subject: agent, Caveats: caveats, TTL: time.Hour, ClientID: "test",
	})
	if err != nil {
		t.Fatalf("delegate: %v", err)
	}

	call := withIdempotencyKey(p.call(context.Background()), uuid.NewV7().String())
	info, _ := connect.CallInfoForClientContext(call)
	info.RequestHeader().Set(auth.HeaderCapability, child.Token)
	resp, err := p.links.CreateShareLink(call, &pbdata.CreateShareLinkRequest{
		Object: p.object, Ttl: durationpb.New(30 * time.Minute),
		DownloadCeiling: &pbdata.CreateShareLinkRequest_MaxDownloads{MaxDownloads: shareVersionedDownloads},
	})
	if err != nil {
		t.Fatalf("CreateShareLink: %v", err)
	}
	path := resp.GetUrl()[strings.Index(resp.GetUrl(), sharelink.PathPrefix):]
	requests, spent := p.usage(t, child.Capability.ID)

	if _, err := p.pool.Exec(context.Background(), `UPDATE limes.capabilities SET expires_at = $2,
		capability = jsonb_set(capability, '{expires_at}', to_jsonb($2::timestamptz)) WHERE id = $1`,
		child.Capability.ID, time.Now().Add(-time.Minute)); err != nil {
		t.Fatalf("expire the capability: %v", err)
	}
	if rec, err := p.deps.Capability.Store.GetRecord(ctx, child.Capability.ID); err != nil || rec.Capability.ExpiresAt.After(time.Now()) {
		t.Fatalf("the capability on record expires at %s (%v), want in the past", rec.Capability.ExpiresAt, err)
	}
	if r := p.redeem(t, path); r.status != http.StatusFound {
		t.Fatalf("after its capability expired the link answered %d, want 302", r.status)
	}
	if gotRequests, gotSpent := p.usage(t, child.Capability.ID); gotRequests != requests || gotSpent != spent {
		t.Errorf("a download charged the creator's capability: %d requests and %s, were %d and %s",
			gotRequests, gotSpent, requests, spent)
	}

	if _, err := capabilities.Revoker.Revoke(ctx, limes.RevokeRequest{CapabilityID: parent.Capability.ID, Note: "test"}); err != nil {
		t.Fatalf("revoke the ancestor: %v", err)
	}
	if r := p.redeem(t, path); r.status != http.StatusGone {
		t.Errorf("after an ancestor was revoked the link answered %d, want 410", r.status)
	}
}

// Every redemption leaves one audit row and one charge, and the link's
// secret is in neither the audit log nor any log line.
func TestARedemptionIsAuditedAndChargedOnce(t *testing.T) {
	const downloads = 3
	price := limes.MustParseAmount("1")
	p := newSharePlane(t, func(c *config.Config) { c.Limits.Share.ChargePerDownload = &price })
	link, path := p.create(t, downloads+1)
	for i := range downloads {
		if r := p.redeem(t, path); r.status != http.StatusFound {
			t.Fatalf("download %d: %d, want 302", i+1, r.status)
		}
	}

	var rows, served int
	if err := p.pool.QueryRow(context.Background(), `SELECT count(*), count(*) FILTER (WHERE convert_from(request_json, 'UTF8')::jsonb->>'outcome' = $3)
		FROM audit_log WHERE action = $1 AND resource_name = $2`,
		auditedRedemption, link.GetName(), sharelink.OutcomeServed).Scan(&rows, &served); err != nil {
		t.Fatal(err)
	}
	if rows != downloads || served != downloads {
		t.Errorf("%d audit rows, %d of them served, want %d", rows, served, downloads)
	}
	requests, spent := p.usage(t, p.linkCapability(t, link))
	if want := price * downloads; requests != downloads || spent != want {
		t.Errorf("the link was charged %d requests and %s, want %d and %s", requests, spent, downloads, want)
	}

	// The string looked for is the secret: it hashes to the one on record.
	secret := path[strings.LastIndex(path, ".")+1:]
	raw, err := base64.RawURLEncoding.DecodeString(secret)
	if err != nil {
		t.Fatalf("decode the link's secret: %v", err)
	}
	digest := sha256.Sum256(raw)
	var known int
	if err := p.pool.QueryRow(context.Background(), `SELECT count(*) FROM share_links WHERE secret_hash = $1`, digest[:]).
		Scan(&known); err != nil {
		t.Fatal(err)
	}
	if known != 1 {
		t.Fatalf("%d links on record hash to the secret looked for, want 1", known)
	}
	if p.logs.Len() == 0 {
		t.Fatal("the plane logged nothing: the check below would pass on no lines")
	}
	for _, e := range p.logs.All() {
		fields, err := json.Marshal(e.ContextMap())
		if err != nil {
			t.Fatalf("encode the fields of %q: %v", e.Message, err)
		}
		if strings.Contains(e.Message, secret) || bytes.Contains(fields, []byte(secret)) {
			t.Errorf("the line %q carries the link's secret", e.Message)
		}
	}
	var leaked int
	if err := p.pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_log a
		WHERE strpos(a::text, $1) > 0 OR strpos(convert_from(a.request_json, 'UTF8'), $1) > 0`, secret).
		Scan(&leaked); err != nil {
		t.Fatal(err)
	}
	if leaked != 0 {
		t.Errorf("%d audit rows carry the link's secret", leaked)
	}
}
