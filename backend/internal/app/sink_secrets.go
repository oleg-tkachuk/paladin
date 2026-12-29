package app

import (
	"context"
	"uuid"

	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/config"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
)

// sinkSecretResolver adapts config.K8sSecretResolver (SecretRef-shaped) to
// worker.SinkSecretResolver (primitive-shaped — the worker package stays
// config-free). Used by every pod that runs sink deliveries: the dispatcher
// pod's drain loop and the admin pod's synchronous TestSubscription.
type sinkSecretResolver struct {
	r *config.RuntimeSecretResolver
}

func (s sinkSecretResolver) ResolveSinkSecret(ctx context.Context, tenantID uuid.UUID, namespace, name, key string) (string, error) {
	return s.r.ResolveTenantSecret(ctx, tenantID, &config.SecretRef{Namespace: namespace, Name: name, Key: key})
}

// NewSinkSecretResolver builds the delivery-time resolver for "k8s:" refs in
// sink-credential fields (see worker/sink_secrets.go). Out-of-cluster the
// underlying resolver errors on use — which is correct: a k8s: ref simply
// cannot be honoured there, and the delivery fails with a clear reason.
// Refs are confined to runtimeNamespace when it is set (ADR-0047), and to the
// Secrets assigned to the subscription's tenant (config.SinkTenantsAnnotation).
func NewSinkSecretResolver(l *zap.Logger, runtimeNamespace string) worker.SinkSecretResolver {
	return sinkSecretResolver{r: config.NewRuntimeSecretResolver(l, runtimeNamespace)}
}
