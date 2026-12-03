package middleware

import (
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/oleg-tkachuk/paladin/backend/internal/rpcerr"
)

// answer is an rpcerr.Answer, as a handler defines one.
type answer struct{}

func (answer) Error() string { return "no object at that key" }
func (answer) Answers()      {}

// An error a handler marks as the answer to the question asked — a lookup's
// "not found" — is routine traffic and logged at debug. The mark only lowers a
// client-side code: it cannot hide the server failing.
func TestAnsweredFailureLevel(t *testing.T) {
	for _, c := range []struct {
		code connect.Code
		want string
		lvl  zapcore.Level
	}{
		{connect.CodeNotFound, msgRPCAnswered, zap.DebugLevel},
		{connect.CodeInternal, msgRPCFailed, zap.ErrorLevel},
		{connect.CodePermissionDenied, msgRPCRefused, zap.WarnLevel},
	} {
		core, logs := observer.New(zap.DebugLevel)
		logFailure(zap.New(core), "/pkg.Svc/Lookup", "req-1", time.Millisecond, rpcerr.New(c.code, answer{}))
		all := logs.All()
		if len(all) != 1 {
			t.Fatalf("%v: wrote %d lines, want 1", c.code, len(all))
		}
		if all[0].Message != c.want || all[0].Level != c.lvl {
			t.Errorf("%v: logged %q at %v, want %q at %v", c.code, all[0].Message, all[0].Level, c.want, c.lvl)
		}
	}
}
