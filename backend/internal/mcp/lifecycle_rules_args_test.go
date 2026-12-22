package mcp

import (
	"testing"
	"time"
)

// Each rule takes exactly one action, and its durations parse.
func TestLifecycleRulesFromArgs(t *testing.T) {
	for name, tc := range map[string]struct {
		arg lifecycleRuleArg
		ok  bool
	}{
		"an expiration":              {lifecycleRuleArg{ID: "r", ExpirationAfter: "720h"}, true},
		"a noncurrent expiration":    {lifecycleRuleArg{ID: "r", NoncurrentAfter: "72h", KeepNewest: 3}, true},
		"both actions":               {lifecycleRuleArg{ID: "r", ExpirationAfter: "1h", NoncurrentAfter: "1h"}, false},
		"no action":                  {lifecycleRuleArg{ID: "r"}, false},
		"a malformed expiration":     {lifecycleRuleArg{ID: "r", ExpirationAfter: "soon"}, false},
		"a malformed noncurrent age": {lifecycleRuleArg{ID: "r", NoncurrentAfter: "soon"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := lifecycleRulesFromArgs([]lifecycleRuleArg{tc.arg})
			if tc.ok != (err == nil) {
				t.Fatalf("err = %v, want ok=%v", err, tc.ok)
			}
			if !tc.ok {
				return
			}
			if n := got[0].GetNoncurrentExpiration(); tc.arg.NoncurrentAfter != "" &&
				(n == nil || n.GetAfter().AsDuration() != 72*time.Hour || n.GetKeepNewest() != tc.arg.KeepNewest) {
				t.Errorf("noncurrent_expiration = %v, want 72h keeping %d", n, tc.arg.KeepNewest)
			}
			if e := got[0].GetExpiration(); tc.arg.ExpirationAfter != "" && (e == nil || e.GetAfter().AsDuration() != 720*time.Hour) {
				t.Errorf("expiration = %v, want 720h", e)
			}
		})
	}
}
