package app

import (
	"github.com/oleg-tkachuk/paladin/backend/internal/config"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/decisionlog"
)

// startDecisionLog records the policy engine's decisions (ADR-0055) in a role
// that answers callers, when the feature is on. StopWatchers writes the last
// of them before the pool closes.
func startDecisionLog(deps *SharedDeps, role config.Role) {
	if !deps.Cfg.Features.AuthzDecisionLog || !role.Builds().TokenAuth {
		return
	}
	rec := decisionlog.New(decisionlog.NewStore(deps.Pool), decisionlog.Options{
		Role:               string(role),
		SamplesPerGroup:    deps.Cfg.AuthzDecisionLog.SamplesPerGroup,
		MaxGroupsPerTenant: deps.Cfg.AuthzDecisionLog.MaxGroupsPerTenant,
	}, deps.Logger.Named("authz-decision-log"))
	deps.PolEngine.SetRecorder(rec)
	rec.Start()
	deps.RegisterWatcherStop(rec.Close)
}
