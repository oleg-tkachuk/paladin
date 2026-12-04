package mcp

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// UpdateObject applies only these mask paths; the RPC refuses any other.
var updateObjectAppliedPaths = []string{"metadata", "tags", "external_ref"}

// The tool must not advertise a field the RPC refuses, nor an empty mask the
// RPC rejects as missing.
func TestUpdateObjectAdvertisesOnlyWhatTheRPCApplies(t *testing.T) {
	const toolName = "paladin_update_object"
	const refusedField = "content_type"
	tool := listedTools(t)[toolName]
	if tool == nil {
		t.Fatalf("%s not listed", toolName)
	}
	raw, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties map[string]struct {
			Description string `json:"description"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	if _, ok := schema.Properties[refusedField]; ok {
		t.Errorf("schema offers %s, which UpdateObject refuses", refusedField)
	}
	if !slices.Contains(schema.Required, "update_mask") {
		t.Errorf("update_mask not required; required = %v", schema.Required)
	}
	mask := schema.Properties["update_mask"].Description
	for _, p := range updateObjectAppliedPaths {
		if !strings.Contains(mask, p) {
			t.Errorf("update_mask description %q omits %s", mask, p)
		}
	}
	for what, text := range map[string]string{"description": tool.Description, "update_mask": mask} {
		if strings.Contains(text, refusedField) {
			t.Errorf("%s mentions %s: %q", what, refusedField, text)
		}
	}
	if strings.Contains(catalogHints[toolName].Description, "content-type") {
		t.Errorf("catalog description mentions content-type: %q", catalogHints[toolName].Description)
	}
}

// An empty mask names nothing to change; the RPC would apply nothing and
// still report success, so the bridge refuses it before any plane is called.
func TestUpdateObjectRefusesAnEmptyMask(t *testing.T) {
	var paths []string
	cs := dialInProcess(t, mustClients(t)(NewInlineClients(InlineHandlers{Data: recordingPlane(&paths)}, "tok")))
	res, err := cs.CallTool(t.Context(), &mcpsdk.CallToolParams{
		Name:      "paladin_update_object",
		Arguments: map[string]any{"name": "objects/o1", "resource_version": "7", "update_mask": []string{}},
	})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if !res.IsError {
		t.Fatal("an empty update_mask was accepted")
	}
	if len(paths) != 0 {
		t.Errorf("an empty mask reached the plane: %v", paths)
	}
}
