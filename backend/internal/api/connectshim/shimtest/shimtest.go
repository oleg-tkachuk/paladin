// Package shimtest holds the request checks every connectshim plane runs over
// its servers.
package shimtest

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"uuid"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// malformed is no resource name, no UUID, no slug and no number. Its prefix
// keeps it from reading as a bare collection name, which may hold any text.
const malformed = "tenants/ /"

// resourceVersionField is the optimistic-concurrency field of a mutation.
const resourceVersionField = "resource_version"

// Requests maps an RPC's method name to a request its server accepts.
type Requests map[string]proto.Message

// PassedOn names the identifiers a shim hands to its handler unparsed, as
// "Method.field", with the reason. One the shim turns out to refuse fails the
// test, so an entry does not outlive its reason.
type PassedOn map[string]string

// RefusesMalformedRequests holds every RPC of server to one property: a
// request with one identifier broken is answered InvalidArgument and never
// reaches the handler.
//
// server is a shim over a double that fails every call with sentinel, so a
// request that got as far as the handler says so. Each request is first sent
// as given, which has to reach the handler; then once for each of its
// identifiers, a populated top-level field holding a resource name, a UUID or
// a resource version, with only that one broken, unless passedOn names it. An RPC with no request in
// requests fails the test.
func RefusesMalformedRequests(ctx context.Context, t *testing.T, server any, sentinel error, requests Requests, passedOn PassedOn) {
	t.Helper()
	srv := reflect.ValueOf(server)
	seen := map[string]bool{}
	for i := range srv.NumMethod() {
		name := srv.Type().Method(i).Name
		method := srv.Method(i)
		if !isRPC(method.Type()) {
			continue
		}
		seen[name] = true
		valid, ok := requests[name]
		if !ok {
			t.Errorf("%T.%s has no request here; add one, so its identifiers are checked", server, name)
			continue
		}
		t.Run(name, func(t *testing.T) {
			if err := call(ctx, method, valid); !errors.Is(err, sentinel) {
				t.Fatalf("the valid request answered %v, want the handler's failure: it never reached the handler", err)
			}
			for _, field := range identifiers(valid) {
				broken := proto.Clone(valid)
				breakField(broken.ProtoReflect(), field)
				err := call(ctx, method, broken)
				if _, ok := passedOn[name+"."+string(field.Name())]; ok {
					if !errors.Is(err, sentinel) {
						t.Errorf("a malformed %s answered %v without reaching the handler; it is no longer passed on", field.Name(), err)
					}
					continue
				}
				if errors.Is(err, sentinel) {
					t.Errorf("a malformed %s reached the handler", field.Name())
					continue
				}
				if got := connect.CodeOf(err); err == nil || got != connect.CodeInvalidArgument {
					t.Errorf("a malformed %s answered %v, want InvalidArgument", field.Name(), err)
				}
			}
		})
	}
	for name := range requests {
		if !seen[name] {
			t.Errorf("%T serves no RPC %s", server, name)
		}
	}
}

// Answers maps an RPC's method name to what its response has to carry: text of
// the response's text form, taken from what the handler answered. An RPC whose
// response is empty by design maps to nil.
type Answers map[string][]string

// CarriesAnswers sends each request to server, a shim over a double that
// succeeds, and holds the response to answers: a shim that dropped what its
// handler returned would answer 200 with an empty body. An RPC of the server
// with no request or no answer fails the test.
func CarriesAnswers(ctx context.Context, t *testing.T, server any, requests Requests, answers Answers) {
	t.Helper()
	srv := reflect.ValueOf(server)
	for i := range srv.NumMethod() {
		name := srv.Type().Method(i).Name
		method := srv.Method(i)
		if !isRPC(method.Type()) {
			continue
		}
		t.Run(name, func(t *testing.T) {
			req, ok := requests[name]
			if !ok {
				t.Fatalf("%T.%s has no request here", server, name)
			}
			want, ok := answers[name]
			if !ok {
				t.Fatalf("%T.%s has no answer here; say what its response carries", server, name)
			}
			out := method.Call([]reflect.Value{reflect.ValueOf(ctx), reflect.ValueOf(req)})
			if err, _ := out[1].Interface().(error); err != nil {
				t.Fatalf("the handler succeeded and the shim answered %v", err)
			}
			resp := out[0].Interface().(proto.Message)
			if !resp.ProtoReflect().IsValid() {
				t.Fatal("the response is nil")
			}
			body, err := prototext.Marshal(resp)
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range want {
				if !strings.Contains(string(body), w) {
					t.Errorf("response %s does not carry %q", body, w)
				}
			}
			if want == nil && proto.Size(resp) != 0 {
				t.Errorf("response %s is not empty; say what it carries", body)
			}
		})
	}
}

var (
	contextType = reflect.TypeFor[context.Context]()
	messageType = reflect.TypeFor[proto.Message]()
	errorType   = reflect.TypeFor[error]()
)

func isRPC(m reflect.Type) bool {
	return m.NumIn() == 2 && m.In(0) == contextType && m.In(1).Implements(messageType) &&
		m.NumOut() == 2 && m.Out(0).Implements(messageType) && m.Out(1) == errorType
}

func call(ctx context.Context, method reflect.Value, req proto.Message) error {
	out := method.Call([]reflect.Value{reflect.ValueOf(ctx), reflect.ValueOf(req)})
	err, _ := out[1].Interface().(error)
	return err
}

func identifiers(m proto.Message) []protoreflect.FieldDescriptor {
	var out []protoreflect.FieldDescriptor
	m.ProtoReflect().Range(func(f protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		if f.Kind() != protoreflect.StringKind || f.IsMap() {
			return true
		}
		value := v.String()
		if f.IsList() {
			value = v.List().Get(0).String()
		}
		if f.Name() == resourceVersionField || isIdentifier(value) {
			out = append(out, f)
		}
		return true
	})
	return out
}

// isIdentifier reports whether value is a UUID or a resource name, as
// "tenants/{tenant}" is; a URL is neither.
func isIdentifier(value string) bool {
	if _, err := uuid.Parse(value); err == nil {
		return true
	}
	return strings.Contains(value, "/") && !strings.Contains(value, "://")
}

func breakField(m protoreflect.Message, f protoreflect.FieldDescriptor) {
	if f.IsList() {
		m.Mutable(f).List().Set(0, protoreflect.ValueOfString(malformed))
		return
	}
	m.Set(f, protoreflect.ValueOfString(malformed))
}
