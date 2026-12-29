package worker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"uuid"

	kafka "github.com/segmentio/kafka-go"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/sdk/go/paladin"
)

// fakeSinkSecrets counts resolutions so tests can pin the TTL cache. The
// counter is atomic: resolveSinkValue calls the resolver outside the cache
// lock, so concurrent first uses reach it together — the case
// TestResolveSinkValue_ConcurrentFirstUse exists for, and which raced on a
// plain int.
type fakeSinkSecrets struct {
	values map[string]string // "ns/name/key" (ns may be "") → value
	calls  atomic.Int64
	err    error
	owner  *uuid.UUID // the one tenant served; nil serves all
}

func (f *fakeSinkSecrets) ResolveSinkSecret(_ context.Context, tenantID uuid.UUID, ns, name, key string) (string, error) {
	f.calls.Add(1)
	if f.err != nil {
		return "", f.err
	}
	if f.owner != nil && *f.owner != tenantID {
		return "", errors.New("not assigned")
	}
	v, ok := f.values[ns+"/"+name+"/"+key]
	if !ok {
		return "", errors.New("secret not found")
	}
	return v, nil
}

func TestParseSinkSecretRef(t *testing.T) {
	cases := []struct {
		ref           string
		ns, name, key string
		malformed     bool
	}{
		{ref: "k8s:hmac/secret", ns: "", name: "hmac", key: "secret"},
		{ref: "k8s:prod/hmac/secret", ns: "prod", name: "hmac", key: "secret"},
		{ref: "k8s:hmac", malformed: true},
		{ref: "k8s:a/b/c/d", malformed: true},
		{ref: "k8s:/key", malformed: true},
		{ref: "k8s:name/", malformed: true},
	}
	for _, c := range cases {
		ns, name, key, err := parseSinkSecretRef(c.ref)
		if c.malformed {
			if !errors.Is(err, errSinkSecretRefMalformed) {
				t.Errorf("%q: err = %v, want errSinkSecretRefMalformed", c.ref, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: unexpected err %v", c.ref, err)
			continue
		}
		if ns != c.ns || name != c.name || key != c.key {
			t.Errorf("%q → (%q,%q,%q), want (%q,%q,%q)", c.ref, ns, name, key, c.ns, c.name, c.key)
		}
	}
}

func TestResolveSinkValue_PassthroughAndRefs(t *testing.T) {
	secrets := &fakeSinkSecrets{values: map[string]string{"/hmac/secret": "s3cr3t"}}
	d := &Dispatcher{Secrets: secrets}

	// Non-ref values pass through untouched, resolver never called.
	got, err := d.resolveSinkValue(context.Background(), uuid.Nil(), "inline-value")
	if err != nil || got != "inline-value" {
		t.Fatalf("passthrough = (%q, %v)", got, err)
	}
	if secrets.calls.Load() != 0 {
		t.Fatalf("resolver called %d times for a non-ref value", secrets.calls.Load())
	}

	// Ref resolves; repeat serves from the TTL cache (one backend call).
	for i := 0; i < 3; i++ {
		got, err = d.resolveSinkValue(context.Background(), uuid.Nil(), "k8s:hmac/secret")
		if err != nil || got != "s3cr3t" {
			t.Fatalf("resolve #%d = (%q, %v)", i, got, err)
		}
	}
	if secrets.calls.Load() != 1 {
		t.Errorf("resolver calls = %d, want 1 (TTL cache)", secrets.calls.Load())
	}
}

func TestResolveSinkValue_NoResolverIsHardError(t *testing.T) {
	d := &Dispatcher{} // Secrets nil
	_, err := d.resolveSinkValue(context.Background(), uuid.Nil(), "k8s:hmac/secret")
	if err == nil || !strings.Contains(err.Error(), "no secret resolver") {
		t.Errorf("err = %v, want the no-resolver hard error", err)
	}
}

// deliverHTTP: a k8s: signing_secret_ref signs with the RESOLVED key, and a
// resolution failure fails the delivery (never signs with the literal ref).
func TestDeliverHTTP_SigningSecretRefResolved(t *testing.T) {
	var (
		gotSig  string
		gotBody []byte
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSig = r.Header.Get(paladin.HeaderWebhookSignature)
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg, _ := json.Marshal(map[string]any{"url": srv.URL, "signing_secret_ref": "k8s:hmac/secret"})
	sub := admindomain.EventSubscription{
		SubscriptionID: uuid.NewV7(),
		TenantID:       uuid.NewV7(),
		SinkKind:       "http",
		SinkConfig:     cfg,
	}
	secrets := &fakeSinkSecrets{values: map[string]string{"/hmac/secret": "resolved-hmac-key"}}
	d := &Dispatcher{HTTPClient: srv.Client(), MaxAttempts: 1, Secrets: secrets}

	if err := d.DeliverOne(context.Background(), sub, "paladin.bucket.updated"); err != nil {
		t.Fatalf("DeliverOne: %v", err)
	}
	// The signature must correspond to the resolved key, not the literal ref.
	if err := paladin.VerifyWebhook("resolved-hmac-key", gotSig, gotBody); err != nil {
		t.Fatalf("signature %q does not verify under the resolved key: %v", gotSig, err)
	}
	if secrets.calls.Load() != 1 {
		t.Errorf("resolver calls = %d, want 1", secrets.calls.Load())
	}

	// Resolution failure → delivery error, no signed request with the literal.
	dErr := &Dispatcher{HTTPClient: srv.Client(), MaxAttempts: 1, Secrets: &fakeSinkSecrets{err: errors.New("rbac denied")}}
	if err := dErr.DeliverOne(context.Background(), sub, "paladin.bucket.updated"); err == nil {
		t.Error("resolution failure must fail the delivery")
	}
}

// deliverKafka: k8s: refs in the SASL fields resolve before the transport
// build, and the pool key is computed over the RESOLVED material.
func TestDeliverKafka_SecretRefResolvedIntoPoolKey(t *testing.T) {
	fake := &fakeKafka{}
	pool := NewKafkaWriterPool(nil)
	var keys []kafkaWriterKey
	pool.newWriter = func([]string, string, *kafka.Transport) kafkaWriter { return fake }
	secrets := &fakeSinkSecrets{values: map[string]string{"/kafka/pass": "pw-1"}}
	d := &Dispatcher{Kafka: pool, Secrets: secrets}

	cfg := kafkaSinkConfig{
		Brokers: "b:9092", Topic: "t",
		SASLMechanism: "plain", SASLUsername: "u", SASLPassword: "k8s:kafka/pass",
	}
	sub := kafkaTestSub(t, cfg)
	if _, err := d.deliverKafka(context.Background(), sub, sinkTestEvent()); err != nil {
		t.Fatalf("deliverKafka: %v", err)
	}
	// The pool key for the RESOLVED password must equal the key computed for
	// an inline config with the same plaintext — proving the key covers the
	// resolved material rather than the ref.
	resolved := cfg
	resolved.SASLPassword = "pw-1"
	pool.mu.Lock()
	for k := range pool.writers {
		keys = append(keys, k)
	}
	pool.mu.Unlock()
	if len(keys) != 1 || keys[0] != newKafkaWriterKey([]string{"b:9092"}, resolved) {
		t.Errorf("pool keys = %v, want the resolved-material key", keys)
	}
}

// TestResolveSinkValue_ConcurrentFirstUse pins the lazy-init of the secret
// cache against a data race: the admin pod shares one Dispatcher across
// concurrent TestSubscription RPCs, so two callers can hit resolveSinkValue's
// first-use path simultaneously. Fails under -race without a synchronized
// init.
func TestResolveSinkValue_ConcurrentFirstUse(t *testing.T) {
	d := &Dispatcher{Secrets: &fakeSinkSecrets{values: map[string]string{"/h/k": "v"}}}
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = d.resolveSinkValue(context.Background(), uuid.Nil(), "k8s:h/k")
		}()
	}
	wg.Wait()
}

// A field that names a Secret but cannot be resolved fails without quoting
// the field: its text sits in a credential field (a SASL password, a NATS
// credentials ref), and the error reaches the TestSubscription response, the
// admin log and the delivery's recorded failure.
func TestResolveSinkValue_ErrorsQuoteNoFieldValue(t *testing.T) {
	const missing = "k8s:prod/kafka-auth/password"
	for name, tc := range map[string]struct {
		d     *Dispatcher
		value string
		want  error
	}{
		"malformed ref": {&Dispatcher{Secrets: &fakeSinkSecrets{}}, "k8s:only-one-part", errSinkSecretRefMalformed},
		"unresolved":    {&Dispatcher{Secrets: &fakeSinkSecrets{values: map[string]string{}}}, missing, errSinkSecretUnresolved},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := tc.d.resolveSinkValue(context.Background(), uuid.Nil(), tc.value)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			body := strings.TrimPrefix(tc.value, sinkSecretPrefix)
			for _, part := range strings.Split(body, "/") {
				if strings.Contains(err.Error(), part) {
					t.Fatalf("error %q quotes %q from the field", err, part)
				}
			}
		})
	}
}

// A value cached for the tenant it belongs to is not served to another that
// names the same ref.
func TestResolveSinkValue_CacheKeepsTenantsApart(t *testing.T) {
	owner, other := uuid.New(), uuid.New()
	d := &Dispatcher{Secrets: &fakeSinkSecrets{values: map[string]string{"/h/k": "v"}, owner: &owner}}
	if got, err := d.resolveSinkValue(context.Background(), owner, "k8s:h/k"); err != nil || got != "v" {
		t.Fatalf("owner = (%q, %v)", got, err)
	}
	if got, err := d.resolveSinkValue(context.Background(), other, "k8s:h/k"); !errors.Is(err, errSinkSecretUnresolved) {
		t.Fatalf("another tenant = (%q, %v), want unresolved", got, err)
	}
}
