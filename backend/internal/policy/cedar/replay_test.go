package cedar

import (
	"crypto/sha256"
	"fmt"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var replayNow = time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)

func replayed(t *testing.T, stored Layers, layer, candidate string, last time.Time, tags map[string]string) ReplayResult {
	t.Helper()
	r, err := NewEngine(fakeStore{}, time.Minute).NewReplay(stored, nil, "acme", layer, candidate)
	require.NoError(t, err)
	tid := uuid.New()
	return r.Decide(&DecisionRequest{
		Principal: Principal{Subject: "u@acme", TenantID: tid, Roles: []string{"reader"}},
		Action:    ActionGetObject,
		Resource:  Resource{TenantID: tid, Collection: "docs", Key: "k", Tags: tags},
		Context:   RequestContext{Now: replayNow},
	}, last)
}

func TestReplayNamesWhatAChangeIsDownTo(t *testing.T) {
	t.Parallel()
	const (
		permitAll  = "permit(principal, action, resource);"
		forbidAll  = "forbid(principal, action, resource);"
		readerOnly = "// readers\npermit(principal, action, resource)\nwhen { principal.roles.contains(\"reader\") };"
		needsTag   = "permit(principal, action, resource);\nforbid(principal, action, resource) when { resource.tags.class == \"x\" };"
	)
	for name, tc := range map[string]struct {
		stored        Layers
		layer, with   string
		before, after bool
		want          []ReplayStatement
	}{
		"nothing changes":     {Layers{Tenant: permitAll}, LayerTenant, readerOnly, true, true, nil},
		"a permit is gone":    {Layers{Tenant: readerOnly}, LayerTenant, "", true, false, []ReplayStatement{{Layer: LayerTenant, Line: 2, Stored: true}}},
		"a permit is new":     {Layers{}, LayerCollection, "\n\n" + permitAll, false, true, []ReplayStatement{{Layer: LayerCollection, Line: 3}}},
		"a forbid is new":     {Layers{Tenant: permitAll, Collection: permitAll}, LayerBucket, "\n" + forbidAll, true, false, []ReplayStatement{{Layer: LayerBucket, Line: 2}}},
		"a forbid is gone":    {Layers{Tenant: permitAll, Bucket: forbidAll}, LayerBucket, "", false, true, []ReplayStatement{{Layer: LayerTenant, Line: 1}, {Layer: LayerBucket, Line: 1, Stored: true}}},
		"it does not hold up": {Layers{Tenant: permitAll}, LayerTenant, needsTag, true, false, []ReplayStatement{{Layer: LayerTenant, Line: 2, Error: "x"}}},
		"a freeze is lifted":  {Layers{Tenant: permitAll, Collection: "not cedar"}, LayerCollection, "", false, true, []ReplayStatement{{Layer: LayerTenant, Line: 1}, {Layer: LayerCollection, Line: 2, Stored: true}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := replayed(t, tc.stored, tc.layer, tc.with, replayNow, nil)
			assert.Equal(t, tc.before, got.Before)
			assert.Equal(t, tc.after, got.After)
			require.Len(t, got.DecidedBy, len(tc.want))
			for i, st := range got.DecidedBy {
				assert.NotEmpty(t, st.Text)
				assert.Equal(t, tc.want[i].Error != "", st.Error != "", "error %q", st.Error)
				st.Text, st.Error = "", tc.want[i].Error
				assert.Equal(t, tc.want[i], st)
			}
		})
	}
}

func TestReplayAcrossATimeBoundary(t *testing.T) {
	t.Parallel()
	const permitAll = "permit(principal, action, resource);"
	until := fmt.Sprintf("permit(principal, action, resource) when { context.now < %d };", replayNow.Add(30*time.Second).Unix())
	l := Layers{Tenant: permitAll}
	assert.True(t, replayed(t, l, LayerTenant, until, replayNow.Add(time.Minute), nil).Undetermined)
	assert.False(t, replayed(t, l, LayerTenant, until, replayNow.Add(time.Second), nil).Undetermined)
	assert.False(t, replayed(t, Layers{Tenant: until}, LayerTenant, until, replayNow.Add(time.Minute), nil).Undetermined,
		"both change alike, so the candidate changes nothing")
}

func TestLayerSpansPointAtEachLayer(t *testing.T) {
	t.Parallel()
	const a, b, c = "permit(principal, action, resource);", "forbid(principal, action, resource);\n", "// c"
	for _, l := range []Layers{{}, {Tenant: a}, {Bucket: b}, {Collection: c}, {Tenant: a, Bucket: b, Collection: c}, {Tenant: a, Collection: b}, {Bucket: a, Collection: c}} {
		layers, joined := EvaluatedLayers(l)
		text := CompiledText(joined)
		spans := layerSpans(layers, joined)
		assert.Equal(t, layerSpan{name: LayerBuiltin}, spans[0])
		n := 1
		for _, layer := range layers {
			if layer.Evaluated == "" {
				continue
			}
			require.Equal(t, layer.Name, spans[n].name)
			assert.Equal(t, layer.Evaluated, text[spans[n].start:spans[n].start+len(layer.Evaluated)], "%+v", l)
			n++
		}
		assert.Len(t, spans, n)
	}
}

func TestReplayKnowsThePolicyThatDecided(t *testing.T) {
	t.Parallel()
	r, err := NewEngine(fakeStore{}, time.Minute).NewReplay(Layers{}, []byte("h"), "", LayerTenant, "")
	require.NoError(t, err)
	assert.True(t, r.SamePolicy(recordedPolicyHash([]byte("h"))))
	assert.False(t, r.SamePolicy([sha256.Size]byte{}))
	_, err = NewEngine(fakeStore{}, time.Minute).NewReplay(Layers{}, nil, "", "nope", "")
	require.Error(t, err)
}

func TestStatementText(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"permit(principal, action, resource);",
		"forbid(principal, action, resource) // not; here\nwhen { context.ip == \"a;\\\";\" };",
	} {
		assert.Equal(t, want, statementText(want+"\npermit(principal, action, resource);"))
	}
	assert.Equal(t, "permit // open", statementText("permit // open"))
}
