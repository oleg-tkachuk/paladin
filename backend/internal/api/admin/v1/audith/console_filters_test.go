package audith

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	celpkg "github.com/oleg-tkachuk/paladin/backend/internal/filter/cel"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
)

// sharedAuditFilters is the table the console's filter builder is held to.
const sharedAuditFilters = "../../../../../../sdk/testdata/audit_filters.json"

// Every filter the console writes compiles, and keeps the entry it describes.
func TestConsoleAuditFilters(t *testing.T) {
	raw, err := os.ReadFile(sharedAuditFilters)
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		// Example is the expression the export dialog offers.
		Example string `json:"example"`
		Cases   []struct {
			Name string `json:"name"`
			View struct {
				Actor string     `json:"actor"`
				From  *time.Time `json:"from"`
				To    *time.Time `json:"to"`
			} `json:"view"`
			Filter  string `json:"filter"`
			Matches bool   `json:"matches"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	if len(table.Cases) == 0 {
		t.Fatal("the shared table holds no case")
	}
	entry := admindomain.AuditEntry{
		ActorSubject:  "0199a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b",
		ActorAudience: "paladin-admin",
		Action:        "/paladin.admin.v1.BucketService/CreateBucket",
		ResourceName:  "storageBackends/be/buckets/pool",
		ErrorMessage:  "already_exists: the bucket exists",
		At:            time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC),
	}
	cel := celpkg.NewEvaluator()
	if _, err := cel.Compile(celpkg.AuditLogSchema, table.Example); err != nil || table.Example == "" {
		t.Errorf("the example %q does not compile: %v", table.Example, err)
	}
	for _, tc := range table.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			prog, err := cel.Compile(celpkg.AuditLogSchema, tc.Filter)
			if err != nil {
				t.Fatalf("compile %s: %v", tc.Filter, err)
			}
			got, err := exportMatch(tc.Filter, prog, entry)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.Matches {
				t.Errorf("%s keeps the entry = %v, want %v", tc.Filter, got, tc.Matches)
			}
			// The actor and the time range narrow the query itself.
			var args admindomain.ListAuditArgs
			applyAuditPushdown(&args, tc.Filter)
			if args.ActorSubject != tc.View.Actor {
				t.Errorf("pushed actor %q, want %q", args.ActorSubject, tc.View.Actor)
			}
			checkBound(t, "from", args.AtGTE, tc.View.From)
			checkBound(t, "to", args.AtLTE, tc.View.To)
		})
	}
}

func checkBound(t *testing.T, name string, got time.Time, want *time.Time) {
	t.Helper()
	if want == nil {
		if !got.IsZero() {
			t.Errorf("pushed %s %s, want none", name, got)
		}
		return
	}
	if !got.Equal(*want) {
		t.Errorf("pushed %s %s, want %s", name, got, *want)
	}
}
