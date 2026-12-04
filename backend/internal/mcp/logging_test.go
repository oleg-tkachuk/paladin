package mcp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/logger"
	"github.com/oleg-tkachuk/paladin/backend/internal/reqctx"
)

const readTool = "paladin_list_backends"

// Every tool call leaves one line, at the level its outcome deserves: the
// platform failing it at Error, a refusal that describes the request at Warn,
// a success at Info.
func TestLogToolOutcome(t *testing.T) {
	cases := []struct {
		name  string
		res   *mcpsdk.CallToolResult
		err   error
		msg   string
		level zapcore.Level
	}{
		{"an unreachable plane", nil, connect.NewError(connect.CodeUnavailable, "dial tcp 10.0.0.1:8080: connection refused"), toolFailedMessage, zapcore.ErrorLevel},
		{"an internal error", nil, connect.NewError(connect.CodeInternal, "pool closed"), toolFailedMessage, zapcore.ErrorLevel},
		{"a transport error", nil, errors.New("context deadline exceeded"), toolFailedMessage, zapcore.ErrorLevel},
		{"a denial", nil, connect.NewError(connect.CodePermissionDenied, "denied by policy"), toolRefusedMessage, zapcore.WarnLevel},
		{"a missing object", nil, connect.NewError(connect.CodeNotFound, "no backend"), toolRefusedMessage, zapcore.WarnLevel},
		{"an argument the bridge refused", nil, refused("period_end: want an RFC 3339 timestamp"), toolRefusedMessage, zapcore.WarnLevel},
		{"an error result", &mcpsdk.CallToolResult{IsError: true}, nil, toolRefusedMessage, zapcore.WarnLevel},
		{"a success", &mcpsdk.CallToolResult{}, nil, toolCalledMessage, zapcore.InfoLevel},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			core, logs := observer.New(zap.DebugLevel)
			logToolOutcome(logger.WithContext(context.Background(), zap.New(core)), readTool, c.res, c.err, time.Millisecond)
			all := logs.All()
			if len(all) != 1 {
				t.Fatalf("logged %d lines, want 1: %v", len(all), all)
			}
			got := all[0]
			if got.Message != c.msg || got.Level != c.level {
				t.Fatalf("logged %q at %v, want %q at %v", got.Message, got.Level, c.msg, c.level)
			}
			if f := got.ContextMap(); f[fieldTool] != readTool || f[fieldPlane] != catalogAudience[readTool] {
				t.Errorf("fields = %v", f)
			}
		})
	}
}

// The SDK's own reports reach the service's log; without a logger it keeps
// its discarding default.
func TestSDKLogger(t *testing.T) {
	if SDKLogger(nil) != nil {
		t.Error("a nil logger made an SDK logger")
	}
	core, logs := observer.New(zap.DebugLevel)
	SDKLogger(zap.New(core)).Error("failed to connect")
	if logs.FilterMessage("failed to connect").Len() != 1 {
		t.Error("the SDK's line did not reach the log")
	}
}

type refusingVerifier struct{}

var errExpired = errors.New("jwt: token is expired")

func (refusingVerifier) Verify(context.Context, string) (*auth.Principal, error) {
	return nil, errExpired
}

// The edge logs why it refused a token, never the token.
func TestRequireBearerLogsWhy(t *testing.T) {
	const token = "eyJhbGciOiJIUzI1NiJ9.e30.sig"
	core, logs := observer.New(zap.DebugLevel)
	h := RequireBearer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("a refused token reached the server")
	}), refusingVerifier{}, "https://mcp.example/.well-known/oauth-protected-resource")
	req := httptest.NewRequestWithContext(logger.WithContext(context.Background(), zap.New(core)), http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	got := logs.FilterMessage(tokenRefusedMessage).All()
	if len(got) != 1 || got[0].Level != zapcore.WarnLevel || got[0].ContextMap()["error"] != errExpired.Error() {
		t.Fatalf("logged %v, want the verifier's reason at Warn", got)
	}
	for _, e := range logs.All() {
		for k, v := range e.ContextMap() {
			if s, ok := v.(string); ok && s == token {
				t.Errorf("field %s carries the token", k)
			}
		}
	}
}

// A key set that would not load is not the token's fault: the edge answers
// 503 without a challenge, so the agent retries rather than re-authorizing,
// and logs the cause at Error rather than as a refused token.
func TestRequireBearerAnswersAKeySetThatWillNotLoad(t *testing.T) {
	keysDown := fmt.Errorf("%w: refresh on miss: dial tcp: connection refused", auth.ErrKeySetUnavailable)
	core, logs := observer.New(zap.DebugLevel)
	h := RequireBearer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("an unchecked token reached the server")
	}), fakeVerifier{err: keysDown}, "https://mcp.example/.well-known/oauth-protected-resource")
	req := httptest.NewRequestWithContext(logger.WithContext(context.Background(), zap.New(core)), http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer eyJhbGciOiJIUzI1NiJ9.e30.sig")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	if c := rec.Header().Get("WWW-Authenticate"); c != "" {
		t.Errorf("WWW-Authenticate = %q, want none", c)
	}
	if logs.FilterMessage(tokenRefusedMessage).Len() != 0 {
		t.Error("a key set that would not load was logged as a refused token")
	}
	if errs := logs.FilterLevelExact(zapcore.ErrorLevel).All(); len(errs) != 1 || errs[0].ContextMap()["error"] != keysDown.Error() {
		t.Fatalf("Error lines = %v, want one with the cause", errs)
	}
}

// Through a real call: a plane that is down leaves a line naming the tool,
// though the model is only told to try again.
func TestToolCallToADownPlaneIsLogged(t *testing.T) {
	plane := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(plane.Close)
	core, logs := observer.New(zap.DebugLevel)
	// The in-process session's handlers run on a context with no logger of
	// its own, so the line goes to the global one.
	t.Cleanup(zap.ReplaceGlobals(zap.New(core)))

	cs := dialInProcess(t, mustClients(t)(NewClientsWithCapability(plane.Client(), plane.URL, plane.URL, plane.URL, "", "cap")))
	res, err := cs.CallTool(t.Context(), &mcpsdk.CallToolParams{Name: readTool, Arguments: map[string]any{}})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if !res.IsError {
		t.Fatal("a call to a down plane succeeded")
	}
	got := logs.FilterMessage(toolFailedMessage).All()
	if len(got) != 1 || got[0].ContextMap()["tool"] != readTool {
		t.Errorf("logged %v, want one line naming %s", got, readTool)
	}
}

// Each tool call is its own request: its line carries an id of its own, and
// the plane is sent the same id, so the two lines join.
func TestEachToolCallHasItsOwnRequestID(t *testing.T) {
	var sent []string
	plane := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent = append(sent, r.Header.Get(reqctx.HeaderRequestID))
		w.Header().Set("Content-Type", "application/proto")
	})
	core, logs := observer.New(zap.DebugLevel)
	t.Cleanup(zap.ReplaceGlobals(zap.New(core)))

	cs := dialInProcess(t, mustClients(t)(NewInlineClients(InlineHandlers{Admin: plane}, "tok")))
	const calls = 2
	for range calls {
		res, err := cs.CallTool(t.Context(), &mcpsdk.CallToolParams{Name: readTool, Arguments: map[string]any{}})
		if err != nil || res.IsError {
			t.Fatalf("call: %v %+v", err, res)
		}
	}
	lines := logs.FilterMessage(toolCalledMessage).All()
	if len(lines) != calls || len(sent) != calls {
		t.Fatalf("logged %d calls, plane saw %d; want %d each", len(lines), len(sent), calls)
	}
	for i, l := range lines {
		if id := l.ContextMap()["request_id"]; id == "" || id != sent[i] {
			t.Errorf("call %d: logged request_id %v, plane got %q", i, id, sent[i])
		}
	}
	if sent[0] == sent[1] {
		t.Errorf("both calls carried request_id %q", sent[0])
	}
}
