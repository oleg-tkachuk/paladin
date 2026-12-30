//go:build integration

package integration

// Share links end to end (ADR-0053): a link made through ShareLinkService is
// redeemed on the share host against real Postgres, real limes metering and
// a real S3 store. The unit suite fakes all three; what only they can show is
// that the download ceiling holds under concurrent redemptions, that the
// tenant budget stops downloads, and that the redirect serves the bytes.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest"
	"go.uber.org/zap/zaptest/observer"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/oleg-tkachuk/limes"
	"github.com/oleg-tkachuk/limes/meter"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/app"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/checksum"
	"github.com/oleg-tkachuk/paladin/backend/internal/config"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/s3adapter"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres"
	"github.com/oleg-tkachuk/paladin/backend/tests/integration/pgharness"
	"github.com/oleg-tkachuk/paladin/backend/tests/testimage"
	pbdata "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1"
	"github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1/paladindatav1connect"
)

const (
	// shareSeaweedImage is the SeaweedFS release the components suite and
	// the compose stack use.
	shareSeaweedImage = "chrislusf/seaweedfs:4.47"
	shareS3Port       = "8333/tcp"
	shareS3Access     = "paladin-test-access"
	shareS3Secret     = "paladin-test-secret-key"
	// shareHost is share.public_url's host: the data mux routes it to the
	// redeemer alone.
	shareHost       = "share.localhost"
	shareBucket     = "paladin-test"
	shareCollection = "docs"
	shareKey        = "report.pdf"
)

// shareS3Identities signs every request as one named identity, never the
// anonymous one, so a GET the store serves is one Paladin signed.
const shareS3Identities = `{
  "identities": [
    {
      "name": "paladin-test",
      "credentials": [{"accessKey": "` + shareS3Access + `", "secretKey": "` + shareS3Secret + `"}],
      "actions": ["Read", "Write", "List", "Admin"]
    }
  ]
}`

func startShareS3(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	const configPath = "/etc/seaweedfs/s3.json"
	if err := testimage.Ensure(ctx, shareSeaweedImage); err != nil {
		t.Fatalf("ensure image: %v", err)
	}
	ctr, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image: shareSeaweedImage,
			Cmd:   []string{"server", "-dir=/data", "-ip.bind=0.0.0.0", "-s3", "-s3.port=8333", "-s3.config=" + configPath},
			Files: []testcontainers.ContainerFile{{
				Reader: strings.NewReader(shareS3Identities), ContainerFilePath: configPath, FileMode: 0o644,
			}},
			ExposedPorts: []string{shareS3Port},
			WaitingFor:   wait.ForHTTP("/status").WithPort(shareS3Port).WithStartupTimeout(90 * time.Second),
		},
		Started: true,
	})
	if err != nil {
		t.Fatalf("start seaweedfs: %v", err)
	}
	t.Cleanup(func() { _ = testcontainers.TerminateContainer(ctr) })
	host, err := ctr.Host(ctx)
	if err != nil {
		t.Fatal(err)
	}
	port, err := ctr.MappedPort(ctx, shareS3Port)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("http://%s:%s", host, port.Port())
}

// sharePlane is the API role with share links on, over one tenant holding
// one stored object.
type sharePlane struct {
	srv   *httptest.Server
	deps  *app.SharedDeps
	links paladindatav1connect.ShareLinkServiceClient
	// objects is the data plane's ObjectService, for a test that writes
	// versions through it.
	objects paladindatav1connect.ObjectServiceClient
	pool    *pgxpool.Pool
	token   string
	tenant  uuid.UUID
	object  string
	body    []byte
	cfg     config.Config
	// logs is every line the plane logged, at every level.
	logs *observer.ObservedLogs
}

func newSharePlane(t *testing.T, mutate func(*config.Config)) *sharePlane {
	t.Helper()
	h := pgharness.Setup(t)
	endpoint := startShareS3(t)

	cfg := wiringConfig(t, h.MigrateDSN)
	cfg.Capability.Enabled = true
	cfg.Capability.IssuerName = "share-links"
	cfg.Features.ShareLinks = true
	cfg.Share.PublicURL = "http://" + shareHost
	cfg.Storage.Backends = map[string]config.StorageBackend{"primary": {
		Kind: "s3-compatible", Endpoint: endpoint, PublicEndpoint: endpoint, Region: "us-east-1", ForcePathStyle: true,
		Auth: config.StorageBackendAuth{Mode: config.AuthModeStaticKeys, AccessKey: shareS3Access, SecretKey: shareS3Secret},
	}}
	if mutate != nil {
		mutate(&cfg)
	}

	p := &sharePlane{tenant: mustCreateTenant(t, h.PoolMigrate, "share-links"), pool: h.PoolMigrate}
	mustCreateCollection(t, h.PoolMigrate, p.tenant, shareCollection)
	objID := mustInsertAvailableObject(t, h.PoolMigrate, p.tenant, shareCollection, shareKey)
	p.object = fmt.Sprintf("tenants/%s/collections/%s/objects/%s", p.tenant, shareCollection, objID)
	p.body = bytes.Repeat([]byte("s"), int(availableObjectSize))
	putObject(t, cfg.Storage, p.tenant, p.body)

	p.cfg = cfg
	p.token = mintData(t, cfg, wiringKeys(t, cfg), p.tenant)
	p.serve(t)
	return p
}

// replica is another API process over the same database and store.
func (p *sharePlane) replica(t *testing.T) *sharePlane {
	t.Helper()
	other := *p
	other.serve(t)
	return &other
}

// serve builds an API process of the plane's config and points the plane at
// it.
func (p *sharePlane) serve(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	db, err := postgres.New(ctx, p.cfg.Datastores.Postgres, zap.NewNop())
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(db.Close)
	// A logging server: a test that fails on an internal error shows its cause.
	var kept zapcore.Core
	kept, p.logs = observer.New(zapcore.DebugLevel)
	log := zaptest.NewLogger(t, zaptest.WrapOptions(zap.WrapCore(func(c zapcore.Core) zapcore.Core {
		return zapcore.NewTee(c, kept)
	})))
	p.deps, err = app.BuildSharedDeps(ctx, p.cfg, db, log, config.RoleAPI.Builds())
	if err != nil {
		t.Fatalf("BuildSharedDeps: %v", err)
	}
	t.Cleanup(p.deps.StopWatchers)
	dataMux, _, _, err := app.AssembleAPIMuxes(ctx, p.deps, app.BuildMeta{Version: "test"})
	if err != nil {
		t.Fatalf("AssembleAPIMuxes: %v", err)
	}
	p.srv = httptest.NewServer(dataMux)
	t.Cleanup(p.srv.Close)
	client := connect.NewClient(connecthttp.NewTransport(http.DefaultClient, p.srv.URL))
	p.links = paladindatav1connect.NewShareLinkServiceClient(client)
	p.objects = paladindatav1connect.NewObjectServiceClient(client)
}

// putObject stores body where the object's row says its bytes are.
func putObject(t *testing.T, storage config.Storage, tenant uuid.UUID, body []byte) {
	t.Helper()
	ctx := context.Background()
	reg := s3adapter.NewBackendRegistry(storage)
	if err := s3adapter.NewProvisionerRouter(reg).CreateBucket(ctx, "primary", shareBucket, ""); err != nil {
		t.Fatal(err)
	}
	path, err := storagepath.ComposePath(tenant, shareCollection, shareKey)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	putURL, headers, _, err := s3adapter.NewObjectRouter(reg).PresignPut(ctx, objecth.PresignPutArgs{
		BackendID: "primary", Bucket: shareBucket, Path: path, ContentType: "application/pdf",
		SizeBytes: int64(len(body)), ChecksumAlgo: checksum.SHA256,
		ChecksumValue: base64.StdEncoding.EncodeToString(sum[:]), TTL: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, putURL, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.ContentLength = int64(len(body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("signed PUT answered %d", resp.StatusCode)
	}
}

func (p *sharePlane) call(ctx context.Context) context.Context {
	ctx, info := connect.NewClientContext(ctx)
	info.RequestHeader().Set("Authorization", "Bearer "+p.token)
	return ctx
}

// create makes a link the given number of downloads long and returns it with
// the path it is redeemed at.
func (p *sharePlane) create(t *testing.T, downloads int64) (*pbdata.ShareLink, string) {
	t.Helper()
	return p.createOn(t, p.object, downloads)
}

// createOn makes a link on object, the given number of downloads long.
func (p *sharePlane) createOn(t *testing.T, object string, downloads int64) (*pbdata.ShareLink, string) {
	t.Helper()
	ctx := withIdempotencyKey(p.call(context.Background()), uuid.NewV7().String())
	resp, err := p.links.CreateShareLink(ctx, &pbdata.CreateShareLinkRequest{
		Object: object, Ttl: durationpb.New(time.Hour),
		DownloadCeiling: &pbdata.CreateShareLinkRequest_MaxDownloads{MaxDownloads: downloads},
	})
	if err != nil {
		t.Fatalf("CreateShareLink: %v", err)
	}
	u, err := url.Parse(resp.GetUrl())
	if err != nil || u.Hostname() != shareHost {
		t.Fatalf("link URL %q: want one on %s", resp.GetUrl(), shareHost)
	}
	return resp.GetShareLink(), u.Path
}

func (p *sharePlane) get(t *testing.T, name string) *pbdata.ShareLink {
	t.Helper()
	l, err := p.links.GetShareLink(p.call(context.Background()), &pbdata.GetShareLinkRequest{Name: name})
	if err != nil {
		t.Fatalf("GetShareLink: %v", err)
	}
	return l
}

// noRedirect answers a redirect with the redirect itself.
var noRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// redeemed is what a redemption answered: its status and, for a redirect,
// where to.
type redeemed struct {
	status   int
	location string
}

// redeem POSTs the link on the share host, as its interstitial does. A
// request that fails reports status 0.
func (p *sharePlane) redeem(t *testing.T, path string) redeemed {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, p.srv.URL+path, nil)
	if err != nil {
		t.Error(err)
		return redeemed{}
	}
	req.Host = shareHost
	resp, err := noRedirect.Do(req)
	if err != nil {
		t.Error(err)
		return redeemed{}
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return redeemed{status: resp.StatusCode, location: resp.Header.Get("Location")}
}

func TestShareLinkRedeemsTheObjectsBytes(t *testing.T) {
	p := newSharePlane(t, nil)
	link, path := p.create(t, 1)

	resp := p.redeem(t, path)
	if resp.status != http.StatusFound {
		t.Fatalf("redeem: %d, want 302", resp.status)
	}
	get, err := http.NewRequestWithContext(context.Background(), http.MethodGet, resp.location, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := http.DefaultClient.Do(get)
	if err != nil {
		t.Fatal(err)
	}
	defer got.Body.Close()
	body, _ := io.ReadAll(got.Body)
	if got.StatusCode != http.StatusOK || !bytes.Equal(body, p.body) {
		t.Fatalf("presigned GET: %d, %d bytes; want 200 and the %d stored", got.StatusCode, len(body), len(p.body))
	}
	if again := p.redeem(t, path); again.status != http.StatusGone {
		t.Fatalf("second redemption of a one-download link: %d, want 410", again.status)
	}
	if l := p.get(t, link.GetName()); l.GetDownloads() != 1 || l.GetState() != pbdata.ShareLinkState_SHARE_LINK_STATE_EXHAUSTED {
		t.Fatalf("after its download: %d downloads, %s", l.GetDownloads(), l.GetState())
	}
}

// Redemptions racing on one link serve exactly its ceiling: the limes
// counter on Postgres, not a read-then-write in Paladin, decides.
func TestConcurrentRedemptionsServeTheCeilingExactly(t *testing.T) {
	const ceiling, racers = 3, 16
	p := newSharePlane(t, nil)
	link, path := p.create(t, ceiling)

	var mu sync.Mutex
	codes := map[int]int{}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range racers {
		wg.Go(func() {
			<-start
			resp := p.redeem(t, path)
			mu.Lock()
			codes[resp.status]++
			mu.Unlock()
		})
	}
	close(start)
	wg.Wait()

	if codes[http.StatusFound] != ceiling || codes[http.StatusGone] != racers-ceiling {
		t.Fatalf("%d racers on a %d-download link: %v, want %d redirects and the rest 410", racers, ceiling, codes, ceiling)
	}
	if l := p.get(t, link.GetName()); l.GetDownloads() != ceiling || l.GetState() != pbdata.ShareLinkState_SHARE_LINK_STATE_EXHAUSTED {
		t.Fatalf("after the race: %d downloads, %s", l.GetDownloads(), l.GetState())
	}
}

// A tenant budget that cannot pay for a download holds the link without
// spending it.
func TestTenantBudgetStopsDownloads(t *testing.T) {
	price := limes.MustParseAmount("1")
	p := newSharePlane(t, func(c *config.Config) { c.Limits.Share.ChargePerDownload = &price })
	budgets, ok := p.deps.Capability.Usage.(interface {
		SetTenantBudget(ctx context.Context, req meter.SetTenantBudgetRequest) (meter.TenantBudget, error)
	})
	if !ok {
		t.Fatal("the capability usage store sets no tenant budget")
	}
	if _, err := budgets.SetTenantBudget(auth.WithActingTenant(context.Background(), p.tenant), meter.SetTenantBudgetRequest{
		TenantID: p.tenant,
		Ceiling:  limes.BudgetCeiling{Max: limes.MustParseAmount("2"), UnitCode: p.deps.Cfg.Capability.Currency},
	}); err != nil {
		t.Fatalf("SetTenantBudget: %v", err)
	}
	link, path := p.create(t, 5)

	for i := range 2 {
		if resp := p.redeem(t, path); resp.status != http.StatusFound {
			t.Fatalf("download %d within the budget: %d, want 302", i+1, resp.status)
		}
	}
	if resp := p.redeem(t, path); resp.status != http.StatusServiceUnavailable {
		t.Fatalf("download past the budget: %d, want 503", resp.status)
	}
	if l := p.get(t, link.GetName()); l.GetDownloads() != 2 || l.GetState() != pbdata.ShareLinkState_SHARE_LINK_STATE_ACTIVE {
		t.Fatalf("over budget: %d downloads, %s; want 2 and still active", l.GetDownloads(), l.GetState())
	}
}
