package mcp

import (
	"encoding/json"
	"errors"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/structpb"

	adminv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1"
	commonv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"
)

// The JSON keys and values the API's own JSON mapping gives an Operation.
const (
	structTypeURL   = "type.googleapis.com/google.protobuf.Struct"
	typeKey         = "@type"
	processedKey    = "processed"
	processedReport = 5
)

// resultJSON decodes a tool result's text as the JSON object it must be.
func resultJSON(t *testing.T, res *mcpsdk.CallToolResult) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(res.Content[0].(*mcpsdk.TextContent).Text), &out); err != nil {
		t.Fatalf("result is not JSON: %v", err)
	}
	return out
}

// A tool result used to be encoding/json over the generated struct: the
// oneof arm under its Go wrapper ("Result"), the enum as a number and an Any
// as base64 bytes. It is the API's JSON now, what any other client reads.
func TestToolResultIsTheAPIsJSON(t *testing.T) {
	progress, err := structpb.NewStruct(map[string]any{processedKey: processedReport})
	if err != nil {
		t.Fatal(err)
	}
	metadata, err := anypb.New(progress)
	if err != nil {
		t.Fatal(err)
	}
	op := &adminv1.Operation{
		Name:     "operations/op1",
		Metadata: metadata,
		Done:     true,
		Result:   &adminv1.Operation_Response{Response: metadata},
		State:    commonv1.OperationState_OPERATION_STATE_SUCCEEDED,
	}
	res, _, err := jsonResult(op, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := resultJSON(t, res)

	if got["state"] != commonv1.OperationState_OPERATION_STATE_SUCCEEDED.String() {
		t.Errorf("state = %v, want the enum's name", got["state"])
	}
	if _, wrapped := got["Result"]; wrapped {
		t.Error("the oneof is written under its Go wrapper")
	}
	md, ok := got["metadata"].(map[string]any)
	if !ok || md[typeKey] != structTypeURL || md["value"].(map[string]any)[processedKey] != float64(processedReport) {
		t.Errorf("metadata = %v, want the Any unpacked under %s", got["metadata"], typeKey)
	}
	if _, ok := got["response"].(map[string]any); !ok {
		t.Errorf("response = %v, want the oneof arm by its field name", got["response"])
	}
}

// A zero is written, not left out: a quota with nothing stored reads usage 0.
func TestToolResultWritesZeroes(t *testing.T) {
	res, _, err := jsonResult(&adminv1.Quota{Usage: &adminv1.QuotaUsage{}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	usage, ok := resultJSON(t, res)["usage"].(map[string]any)
	if !ok {
		t.Fatalf("result has no usage object")
	}
	for _, key := range []string{"total_bytes", "object_count"} {
		if usage[key] != "0" {
			t.Errorf("usage.%s = %v, want \"0\"", key, usage[key])
		}
	}
}

// An error from the call is the tool's error, not a result.
func TestToolResultPassesTheCallsError(t *testing.T) {
	errCall := errors.New("call failed")
	res, _, err := jsonResult((*adminv1.Operation)(nil), errCall)
	if !errors.Is(err, errCall) || res != nil {
		t.Fatalf("res, err = %v, %v; want no result and the call's error", res, err)
	}
}

// A result the bridge builds itself keeps its own json tags.
func TestLocalResultUsesTheTypesTags(t *testing.T) {
	const jkt = "thumbprint"
	res, _, err := localResult(bridgeKeyResult{ConfirmationJKT: jkt})
	if err != nil {
		t.Fatal(err)
	}
	if got := resultJSON(t, res); got["confirmation_jkt"] != jkt {
		t.Errorf("result = %v, want confirmation_jkt", got)
	}
}
