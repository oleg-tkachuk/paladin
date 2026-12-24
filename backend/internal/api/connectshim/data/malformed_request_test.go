package data

import (
	"testing"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/connectshim/shimtest"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/sharelinkh"
	"github.com/oleg-tkachuk/paladin/backend/internal/sharelink/sharelinktest"
)

func TestDataShimsRefuseMalformedRequests(t *testing.T) {
	links, svc := sharelinktest.New(t)
	links.Err = errBoom
	requests := dataRequests()
	for name, server := range map[string]any{
		"Object": &ObjectServer{
			H:        failingHandler{err: errBoom},
			Versions: failingVersions{err: errBoom},
			Locks:    failingLocks{err: errBoom},
			Taints:   failingTaints{err: errBoom},
		},
		"Batch":            &BatchServer{H: failingBatch{}},
		"Multipart":        &MultipartServer{H: failingMultipart{}},
		"ObjectTag":        &ObjectTagServer{H: failingTags{}},
		"Presign":          &PresignServer{H: failingPresign{}},
		"Operation":        &OperationServer{H: failingOperations{}},
		"ShareLink":        NewShareLinkServer(sharelinkh.NewHandler(svc, links, allowAll{})),
		"StorageBootstrap": &StorageBootstrapServer{H: failingBootstrap{}},
	} {
		t.Run(name, func(t *testing.T) {
			shimtest.RefusesMalformedRequests(ctxTenant(tenantA), t, server, errBoom, requests[name], nil)
		})
	}
}
