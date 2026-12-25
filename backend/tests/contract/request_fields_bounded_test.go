package contract

import (
	"slices"
	"strings"
	"testing"

	"buf.build/gen/go/bufbuild/protovalidate/protocolbuffers/go/buf/validate"
	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	// Registers the services of every plane.
	_ "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1"
	_ "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1"
	_ "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/iam/v1"
)

// contractPackage prefixes every package of the contract.
const contractPackage = "paladin."

// TestEveryRequestFieldIsBounded proves that a caller cannot fill any text,
// list or map of a request without limit: each declares its largest size
// beside it in the contract, where protovalidate refuses a larger one before
// a handler or the store sees it, and where a client can read it.
//
// The request's own size cap is no substitute: it lets one field take all of
// it. A field the contract marks OUTPUT_ONLY is left out, since a server
// ignores what a request puts there, and so are messages of other packages,
// whose fields this contract does not declare.
func TestEveryRequestFieldIsBounded(t *testing.T) {
	t.Parallel()

	requests := 0
	seen := map[protoreflect.FullName]bool{}
	var walk func(protoreflect.MessageDescriptor)
	walk = func(m protoreflect.MessageDescriptor) {
		if seen[m.FullName()] || !strings.HasPrefix(string(m.FullName()), contractPackage) {
			return
		}
		seen[m.FullName()] = true
		for i := range m.Fields().Len() {
			f := m.Fields().Get(i)
			if isOutputOnly(f) {
				continue
			}
			for _, missing := range unbounded(f) {
				t.Errorf("%s needs %s", f.FullName(), missing)
			}
			if f.IsMap() {
				f = f.MapValue()
			}
			if f.Message() != nil {
				walk(f.Message())
			}
		}
	}
	protoregistry.GlobalFiles.RangeFiles(func(fd protoreflect.FileDescriptor) bool {
		if !strings.HasPrefix(string(fd.Package())+".", contractPackage) {
			return true
		}
		for i := range fd.Services().Len() {
			methods := fd.Services().Get(i).Methods()
			for j := range methods.Len() {
				requests++
				walk(methods.Get(j).Input())
			}
		}
		return true
	})
	if requests == 0 {
		t.Fatal("found no RPC: the check no longer sees the contract")
	}
}

func isOutputOnly(f protoreflect.FieldDescriptor) bool {
	behaviors, _ := proto.GetExtension(f.Options(), annotations.E_FieldBehavior).([]annotations.FieldBehavior)
	return slices.Contains(behaviors, annotations.FieldBehavior_OUTPUT_ONLY)
}

// unbounded names the rules f lacks to have a largest size.
func unbounded(f protoreflect.FieldDescriptor) []string {
	rules, _ := proto.GetExtension(f.Options(), validate.E_Field).(*validate.FieldRules)
	var missing []string
	switch {
	case f.IsMap():
		if !rules.GetMap().HasMaxPairs() {
			missing = append(missing, "map.max_pairs")
		}
		if unboundedString(f.MapKey(), rules.GetMap().GetKeys()) {
			missing = append(missing, "map.keys.string.max_len")
		}
		if unboundedString(f.MapValue(), rules.GetMap().GetValues()) {
			missing = append(missing, "map.values.string.max_len")
		}
	case f.IsList():
		if !rules.GetRepeated().HasMaxItems() {
			missing = append(missing, "repeated.max_items")
		}
		if unboundedString(f, rules.GetRepeated().GetItems()) {
			missing = append(missing, "repeated.items.string.max_len")
		}
	case unboundedString(f, rules):
		missing = append(missing, "string.max_len")
	}
	return missing
}

// unboundedString reports whether f is text that rules let grow without limit.
// max_bytes, len and a closed set of values bound it as max_len does, and so
// do uuid and a pattern that repeats nothing without a count.
func unboundedString(f protoreflect.FieldDescriptor, rules *validate.FieldRules) bool {
	if f.Kind() != protoreflect.StringKind {
		return false
	}
	s := rules.GetString()
	return !s.HasMaxLen() && !s.HasMaxBytes() && !s.HasLen() && !s.HasConst() &&
		len(s.GetIn()) == 0 && !s.GetUuid() && !boundedPattern(s.GetPattern())
}

func boundedPattern(pattern string) bool {
	return strings.HasPrefix(pattern, "^") && strings.HasSuffix(pattern, "$") &&
		!strings.ContainsAny(pattern, "*+") && !strings.Contains(pattern, ",}")
}

func TestBoundedPattern(t *testing.T) {
	t.Parallel()
	for pattern, want := range map[string]bool{
		"":                        false,
		"^[A-Za-z0-9_-]{43}$":     true,
		"[a-z]{3}":                false,
		"^[a-z]+$":                false,
		"^[a-z]{3,}$":             false,
		"^[a-z]([a-z0-9]{0,61})$": true,
	} {
		if got := boundedPattern(pattern); got != want {
			t.Errorf("boundedPattern(%q) = %v, want %v", pattern, got, want)
		}
	}
}
