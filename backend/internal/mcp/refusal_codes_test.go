package mcp

import (
	"strings"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// A call the bridge refuses before any plane sees it tells the model a code,
// as a plane's refusal does, so the model can tell its own mistake from the
// platform failing.
func TestBridgeRefusalsCarryACode(t *testing.T) {
	cases := []struct {
		tool string
		args map[string]any
		code string
	}{
		{"paladin_billing_summary", map[string]any{"tenant_id": "01a0f4e1-317d-7b26-b084-756c50a82939", "period_end": "yesterday"}, "invalid_argument"},
		{"paladin_update_object", map[string]any{"name": "objects/o1", "resource_version": "7", "update_mask": []string{}}, "invalid_argument"},
		{"paladin_get_bridge_key", map[string]any{}, "failed_precondition"},
	}
	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			var paths []string
			plane := recordingPlane(&paths)
			cs := dialInProcess(t, mustClients(t)(NewInlineClients(InlineHandlers{Admin: plane, Data: plane}, "tok")))
			res, err := cs.CallTool(t.Context(), &mcpsdk.CallToolParams{Name: tc.tool, Arguments: tc.args})
			if err != nil {
				t.Fatalf("CallTool: %v", err)
			}
			text := res.Content[0].(*mcpsdk.TextContent).Text
			if !res.IsError || !strings.HasPrefix(text, tc.code+": ") {
				t.Fatalf("result %q (isError=%v), want it to start with %s", text, res.IsError, tc.code)
			}
		})
	}
}
