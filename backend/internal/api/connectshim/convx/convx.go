// Package convx holds the proto-conversion helpers every connectshim plane
// needs.
//
// These existed as per-plane copies — admin, data and iam each carried their
// own parseRV, pageResponseProto, tsProto and tsPtrProto, along with their own
// tests for them. Most were byte-identical, so the duplication was merely
// noise. parseRV was not:
//
//	admin/data:  strconv.ParseInt(s, 10, 64)
//	iam:         a hand-rolled digit loop
//
// The hand-rolled one overflowed silently — "9223372036854775808" parsed to
// -9223372036854775808 with no error — and rejected "-1" that the others
// accepted. The same resource_version therefore meant different things
// depending on which plane received it, which is not a thing an OCC guard can
// afford. One implementation removes the divergence by construction.
package convx

import (
	"fmt"
	"strconv"

	"time"

	"connectrpc.com/connect/v2"
	commonpb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// ParseRV decodes a resource_version string into the int64 the domain uses.
//
// An empty string is 0, which every caller reads as "no OCC guard supplied" —
// the handlers decide whether that is allowed. Anything else must be a base-10
// integer that fits in an int64; out-of-range input is an error rather than a
// wrapped value.
func ParseRV(s string) (int64, error) {
	if s == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid resource_version %q: %w", s, err)
	}
	return n, nil
}

// RequireRV is ParseRV for a call that changes an existing resource: the
// version is the one the caller read, so anything below 1 is refused.
//
// The schema's min_len lets "0" through, and expected_version=0 disables the
// check in SQL, so a zero that reached the store was a blind write answered
// with success. SetQuota and TenantBudgetService/SetTenantBudget use ParseRV instead:
// there "0" asserts that no row exists yet.
func RequireRV(s string) (int64, error) {
	rv, err := ParseRV(s)
	if err != nil {
		return 0, connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	if rv < 1 {
		return 0, connect.NewError(connect.CodeInvalidArgument,
			"resource_version is required: read the resource first and pass the version it carries")
	}
	return rv, nil
}

// ResourceVersion renders a version for the wire. Zero becomes "" — the
// absent-guard form ParseRV round-trips.
func ResourceVersion(v int64) string {
	if v == 0 {
		return ""
	}
	return strconv.FormatInt(v, 10)
}

// PageResponseProto returns nil for an empty cursor, so a final page carries
// no page field at all rather than an empty token a client might re-send.
func PageResponseProto(next string) *commonpb.PageResponse {
	if next == "" {
		return nil
	}
	return &commonpb.PageResponse{NextPageToken: next}
}

// TsProto converts a time to a protobuf timestamp; the zero time becomes nil,
// so "unset" stays distinguishable from "the epoch".
func TsProto(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

// TsPtrProto is TsProto for an optional time.
func TsPtrProto(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return TsProto(*t)
}

// The names the domain and the database give the object-lock modes.
const (
	lockModeGovernance = "GOVERNANCE"
	lockModeCompliance = "COMPLIANCE"
)

// LockModeProto names a domain lock mode in the contract; none is unspecified.
func LockModeProto(mode string) commonpb.ObjectLockMode {
	switch mode {
	case lockModeGovernance:
		return commonpb.ObjectLockMode_OBJECT_LOCK_MODE_GOVERNANCE
	case lockModeCompliance:
		return commonpb.ObjectLockMode_OBJECT_LOCK_MODE_COMPLIANCE
	default:
		return commonpb.ObjectLockMode_OBJECT_LOCK_MODE_UNSPECIFIED
	}
}

// LockModeFromProto is the domain's name of a lock mode, "" for unspecified.
func LockModeFromProto(mode commonpb.ObjectLockMode) string {
	switch mode {
	case commonpb.ObjectLockMode_OBJECT_LOCK_MODE_GOVERNANCE:
		return lockModeGovernance
	case commonpb.ObjectLockMode_OBJECT_LOCK_MODE_COMPLIANCE:
		return lockModeCompliance
	default:
		return ""
	}
}
