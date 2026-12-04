package multiparth

import (
	"errors"
	"fmt"
	"testing"

	"connectrpc.com/connect/v2"

	"uuid"
)

// A part list the store refuses (an ETag it never issued, a part too small)
// is the caller's to fix; anything else the store fails with stays internal.
func TestCompleteMapsTheStoresRefusalOfTheParts(t *testing.T) {
	cases := map[string]struct {
		storeErr error
		want     connect.Code
	}{
		"parts rejected":         {fmt.Errorf("complete multipart: %w", ErrPartsRejected), connect.CodeFailedPrecondition},
		"store failed otherwise": {errors.New("connection reset"), connect.CodeInternal},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			tid := uuid.New()
			storage := &fakeStorage{completeFn: func([]PartETag) (string, int64, error) { return "", 0, tc.storeErr }}
			_, err := newHandler(sessionRepo(tid), storage, allow()).
				CompleteMultipartUpload(authedCtx(tid), CompleteArgs{UploadID: "up-1", Parts: completeParts()})
			wantCode(t, err, tc.want)
		})
	}
}
