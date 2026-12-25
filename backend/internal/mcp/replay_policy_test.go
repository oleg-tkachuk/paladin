package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	adminv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1"
	"github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1/paladinadminv1connect"
)

const (
	replayLayer     = "tenants/acme/collections/docs"
	replayCandidate = `forbid (principal, action == Action::"GetObject", resource);`
	replayReader    = "agent:nightly"
)

// replayPlane answers ReplayPolicy with one caller that would be denied and
// keeps the request.
type replayPlane struct {
	paladinadminv1connect.UnimplementedPolicyServiceHandler
	got *adminv1.ReplayPolicyRequest
}

func (p *replayPlane) ReplayPolicy(_ context.Context, req *adminv1.ReplayPolicyRequest) (*adminv1.ReplayPolicyResponse, error) {
	p.got = req
	return &adminv1.ReplayPolicyResponse{
		Changes: []*adminv1.PolicyChange{{
			Kind:             adminv1.PolicyChangeKind_POLICY_CHANGE_KIND_NEWLY_DENIED,
			PrincipalSubject: replayReader,
		}},
		Coverage: &adminv1.ReplayCoverage{HoursWithoutRecording: 2},
	}, nil
}

func replaySession(t *testing.T) (*replayPlane, *mcpsdk.ClientSession) {
	t.Helper()
	plane := &replayPlane{}
	server := connect.NewServer()
	paladinadminv1connect.RegisterPolicyServiceHandler(server, plane)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return plane, dialInProcess(t, mustClients(t)(NewClients(ts.Client(), ts.URL, ts.URL, ts.URL, "tok")))
}

// An agent replays a draft: the layer, the text and the interval reach
// PolicyService as it asked, and what changes comes back with the coverage it
// has to be read with.
func TestReplayPolicyReportsWhoLosesAccessAndTheCoverage(t *testing.T) {
	plane, cs := replaySession(t)
	start := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	end := start.Add(48 * time.Hour)

	res, err := cs.CallTool(t.Context(), &mcpsdk.CallToolParams{
		Name: "paladin_replay_policy",
		Arguments: map[string]any{
			"resource_name": replayLayer, "cedar_policy": replayCandidate,
			"start_time": start.Format(time.RFC3339), "end_time": end.Format(time.RFC3339),
		},
	})
	if err != nil || res.IsError {
		t.Fatalf("call: %v %+v", err, res)
	}
	if plane.got.GetResourceName() != replayLayer || plane.got.GetCedarPolicy() != replayCandidate ||
		!plane.got.GetStartTime().AsTime().Equal(start) || !plane.got.GetEndTime().AsTime().Equal(end) {
		t.Errorf("PolicyService got %+v", plane.got)
	}
	text, ok := res.Content[0].(*mcpsdk.TextContent)
	if !ok {
		t.Fatalf("content = %T, want text", res.Content[0])
	}
	var got struct {
		Changes []struct {
			Kind             string `json:"kind"`
			PrincipalSubject string `json:"principal_subject"`
		} `json:"changes"`
		Coverage struct {
			HoursWithoutRecording int32 `json:"hours_without_recording"`
		} `json:"coverage"`
	}
	if err := json.Unmarshal([]byte(text.Text), &got); err != nil {
		t.Fatalf("result %q: %v", text.Text, err)
	}
	if len(got.Changes) != 1 || got.Changes[0].Kind != "POLICY_CHANGE_KIND_NEWLY_DENIED" ||
		got.Changes[0].PrincipalSubject != replayReader || got.Coverage.HoursWithoutRecording != 2 {
		t.Errorf("result = %+v", got)
	}
}

// Without an interval the server chooses one; a time it cannot read is refused
// before the call.
func TestReplayPolicyInterval(t *testing.T) {
	plane, cs := replaySession(t)
	call := func(extra map[string]any) *mcpsdk.CallToolResult {
		t.Helper()
		args := map[string]any{"resource_name": replayLayer, "cedar_policy": ""}
		for k, v := range extra {
			args[k] = v
		}
		res, err := cs.CallTool(t.Context(), &mcpsdk.CallToolParams{Name: "paladin_replay_policy", Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if res := call(nil); res.IsError || plane.got.GetStartTime() != nil || plane.got.GetEndTime() != nil {
		t.Errorf("no interval: result %+v, PolicyService got %+v", res, plane.got)
	}
	plane.got = nil
	if res := call(map[string]any{"start_time": "yesterday"}); !res.IsError || plane.got != nil {
		t.Errorf("unreadable start: result %+v, PolicyService got %+v", res, plane.got)
	}
}
