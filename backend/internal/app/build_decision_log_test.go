package app

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/config"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
)

func TestStartDecisionLog(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		role config.Role
		on   bool
		want int
	}{
		"plane":  {config.RoleAPI, true, 1},
		"worker": {config.RoleWorker, true, 0},
		"off":    {config.RoleAPI, false, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pool, err := pgxpool.New(t.Context(), "postgres://nobody@127.0.0.1:1/none?sslmode=disable")
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			deps := &SharedDeps{Logger: zap.NewNop(), Pool: pool, PolEngine: cedar.NewEngine(nil, time.Minute)}
			deps.Cfg.Features.AuthzDecisionLog = tc.on
			startDecisionLog(deps, tc.role)
			if got := len(deps.watcherStops); got != tc.want {
				t.Errorf("%d recorders to stop, want %d", got, tc.want)
			}
			deps.StopWatchers()
		})
	}
}
