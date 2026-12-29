// Package mcp wires the Paladin three-plane Connect API into a Model Context
// Protocol server.
//
// Built on top of github.com/modelcontextprotocol/go-sdk: tool schemas are
// inferred from typed input structs (one struct per tool), and the SDK
// handles JSON-RPC framing, transport (stdio / streamable HTTP), session
// state, schema validation, and notification fan-out for us. The bridge
// itself is just a glue layer that owns the Connect clients and translates
// each MCP tool call into a single Connect RPC.
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/logger"
	"github.com/oleg-tkachuk/paladin/backend/internal/reqctx"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/checksum"
	"github.com/oleg-tkachuk/paladin/sdk/go/paladin"

	"connectrpc.com/connect/v2"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	adminv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1"
	adminv1connect "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1/paladinadminv1connect"
	commonv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"
	datav1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1"
	datav1connect "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1/paladindatav1connect"
	iamv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/iam/v1"
	iamv1connect "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/iam/v1/paladiniamv1connect"
)

// Clients is the bundle of Connect clients the MCP bridge dispatches to.
type Clients struct {
	HTTP        *http.Client
	AdminURL    string
	DataURL     string
	IAMURL      string
	BearerToken string

	Backend  adminv1connect.BackendServiceClient
	Bucket   adminv1connect.BucketServiceClient
	Tenant   adminv1connect.TenantServiceClient
	OKey     adminv1connect.CollectionServiceClient
	Policy   adminv1connect.PolicyServiceClient
	Quota    adminv1connect.QuotaServiceClient
	Audit    adminv1connect.AuditLogServiceClient
	EventSub adminv1connect.EventSubscriptionServiceClient
	CEL      adminv1connect.CELServiceClient
	System   adminv1connect.SystemServiceClient
	Budget   adminv1connect.TenantBudgetServiceClient
	Billing  adminv1connect.BillingServiceClient
	PlatOp   adminv1connect.PlatformOperationServiceClient

	Object        datav1connect.ObjectServiceClient
	Multipart     datav1connect.MultipartUploadServiceClient
	Presign       datav1connect.PresignServiceClient
	ObjectTag     datav1connect.ObjectTagServiceClient
	Batch         datav1connect.BatchServiceClient
	DataOperation datav1connect.OperationServiceClient
	ShareLink     datav1connect.ShareLinkServiceClient

	Auth  iamv1connect.AuthServiceClient
	Users iamv1connect.UserServiceClient

	// BridgeKey signs a DPoP proof for every call that forwards a
	// capability. Nil: the bridge forwards unbound capabilities only.
	BridgeKey *BridgeKey
}

// ClientOption configures NewClientsWithCapability.
type ClientOption func(*clientOptions)

type clientOptions struct {
	bridgeKey *BridgeKey
}

// WithBridgeKey has the bridge prove possession of key on every call that
// forwards a capability, so one delegated to key.JKT is accepted. An
// unbound capability is unaffected: the planes check a proof only for a
// key-bound one.
func WithBridgeKey(key *BridgeKey) ClientOption {
	return func(o *clientOptions) { o.bridgeKey = key }
}

// NewClients constructs a Clients bundle. Bearer is the access token the MCP
// service-account holds; it is sent on every outbound Connect request whose
// MCP request carried none of its own.
func NewClients(httpc *http.Client, adminURL, dataURL, iamURL, bearer string) (*Clients, error) {
	return NewClientsWithCapability(httpc, adminURL, dataURL, iamURL, bearer, "")
}

// NewClientsWithCapability is the cap-aware constructor. capabilityToken
// (when non-empty) is forwarded as `X-Paladin-Capability` on every outbound
// Connect call so the destination plane's auth.CapabilityInterceptor
// sees and stamps it on the request context.
//
// The two tokens stack: bearer is the JWT auth (admin / iam audience),
// capabilityToken is the optional capability that grants fine-grained
// caveats. Either or both may be present. Empty values are not sent.
//
// Both are defaults: a call made for an MCP request that carried credentials
// (withRequestCredentials) sends that request's instead. The clients are the
// Go SDK's (paladin.Connect), which also stamps the idempotency keys —
// the agent's own idempotency_key field when it set one, a fresh key on every
// other call with side effects. A plane given no URL has no clients.
//
// MCP HTTP transport forwards the capability via the same X-Paladin-Capability
// header the streamable-HTTP getServer hook reads — see cmd/server/serve_mcp.go.
func NewClientsWithCapability(
	httpc *http.Client, adminURL, dataURL, iamURL, bearer, capabilityToken string, opts ...ClientOption,
) (*Clients, error) {
	if httpc == nil {
		httpc = http.DefaultClient
	}
	var o clientOptions
	for _, opt := range opts {
		opt(&o)
	}
	defaults := Credentials{Bearer: bearer, Capability: capabilityToken}
	var tokens paladin.TokenSource = requestTokens{defaults: defaults}
	sdkOpts := []paladin.Option{
		paladin.WithHTTPClient(forwardingRequestID(httpc)),
		paladin.WithTokens(tokens),
		paladin.WithCapabilitySource(func(ctx context.Context) string {
			return credentialsFrom(ctx, defaults).Capability
		}),
	}
	if o.bridgeKey != nil {
		sdkOpts = append(sdkOpts, paladin.WithDPoP(o.bridgeKey.Signer))
	}
	p, err := paladin.Connect(paladin.Endpoints{Admin: adminURL, Data: dataURL, IAM: iamURL}, sdkOpts...)
	if err != nil {
		return nil, fmt.Errorf("mcp: upstream clients: %w", err)
	}
	c := &Clients{
		HTTP:        httpc,
		AdminURL:    adminURL,
		DataURL:     dataURL,
		IAMURL:      iamURL,
		BearerToken: bearer,
		BridgeKey:   o.bridgeKey,
	}
	if a := p.Admin; a != nil {
		c.Backend, c.Bucket, c.Tenant, c.OKey = a.Backend, a.Bucket, a.Tenant, a.Collection
		c.Policy, c.Quota, c.Audit, c.EventSub = a.Policy, a.Quota, a.AuditLog, a.EventSubscription
		c.CEL, c.System, c.Budget, c.Billing, c.PlatOp = a.CEL, a.System, a.TenantBudget, a.Billing, a.PlatformOperation
	}
	if d := p.Data; d != nil {
		c.Object, c.Multipart, c.Presign = d.Object, d.MultipartUpload, d.Presign
		c.ObjectTag, c.Batch, c.DataOperation = d.ObjectTag, d.Batch, d.Operation
		c.ShareLink = d.ShareLink
	}
	if i := p.IAM; i != nil {
		c.Auth, c.Users = i.Auth, i.User
	}
	return c, nil
}

// requestTokens is the bridge's paladin.TokenSource: the bearer of the MCP
// request a call is made for, else the session's. An empty one sends no
// Authorization, for a caller holding only a capability.
type requestTokens struct {
	defaults Credentials
}

func (s requestTokens) Token(ctx context.Context, _ string) (string, error) {
	return credentialsFrom(ctx, s.defaults).Bearer, nil
}

// NewServer constructs an MCP server with the Paladin tool / resource / prompt
// catalog wired up. The ToolFilter selects which tools are registered;
// see internal/mcp/profile.go for the YAML-driven gating model.
//
// log receives what the SDK reports of its own failures, which it discards
// without a logger; nil keeps them discarded.
func NewServer(name, version string, c *Clients, filter *ToolFilter, log *zap.Logger) *mcpsdk.Server {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: name, Version: version}, &mcpsdk.ServerOptions{
		Logger: SDKLogger(log),
		// An empty (non-nil) ServerCapabilities suppresses the SDK's nil
		// default of {"logging":{}}, which it advertises "for historical
		// reasons". We implement no logging handler, and the feature is
		// deprecated as of protocol version 2026-07-28 (SEP-2577) along with
		// roots and sampling — so advertising it told clients we support a
		// dying feature we never had. Tools / resources / prompts are still
		// inferred from the registrations below; only the unset fields are
		// inferred, so leaving them nil here is what we want.
		Capabilities: &mcpsdk.ServerCapabilities{},
	})
	registerReadTools(srv, c, filter)
	registerWriteTools(srv, c, filter)
	registerBridgeKeyTool(srv, c, filter)
	registerLifecycleTools(srv, c, filter)
	registerResources(srv, c, filter)
	registerPrompts(srv, filter)
	return srv
}

// Credentials are what the bridge presents to the planes on a caller's
// behalf: the bearer and the optional capability.
type Credentials struct {
	Bearer     string
	Capability string
}

type credentialsKey struct{}

// withRequestCredentials puts the credentials of the HTTP request carrying
// this MCP message on ctx, so the planes are called with the token the
// caller holds now — not the one that opened the session, which may have
// expired or been refreshed since. A stdio request has no header and leaves
// ctx alone; the Clients' defaults apply.
func withRequestCredentials(ctx context.Context, extra *mcpsdk.RequestExtra) context.Context {
	if extra == nil || extra.Header == nil {
		return ctx
	}
	return context.WithValue(ctx, credentialsKey{}, Credentials{
		Bearer:     headerToken(extra.Header),
		Capability: extra.Header.Get(paladin.HeaderCapability),
	})
}

func credentialsFrom(ctx context.Context, defaults Credentials) Credentials {
	if c, ok := ctx.Value(credentialsKey{}).(Credentials); ok {
		return c
	}
	return defaults
}

// addTool wraps mcpsdk.AddTool with the active ToolFilter so the
// registration call sites stay tight. When the filter denies a name
// the call is a no-op — the tool simply doesn't appear in ListTools.
// Every handler runs with the calling request's credentials.
func addTool[Args any](
	srv *mcpsdk.Server,
	filter *ToolFilter,
	tool *mcpsdk.Tool,
	handler func(context.Context, *mcpsdk.CallToolRequest, Args) (*mcpsdk.CallToolResult, any, error),
) {
	if filter != nil && !filter.Allow(tool.Name) {
		return
	}
	annotate(tool)
	mcpsdk.AddTool(srv, tool, func(ctx context.Context, req *mcpsdk.CallToolRequest, args Args) (*mcpsdk.CallToolResult, any, error) {
		// Each call is its own request: the session's context carries one id
		// for every call made on it, which joins nothing to anything.
		ctx = reqctx.WithRequestID(ctx, uuid.New().String())
		start := time.Now()
		res, out, err := handler(withRequestCredentials(ctx, req.Extra), req, args)
		logToolOutcome(ctx, tool.Name, res, err, time.Since(start))
		if err != nil {
			return res, out, toolError(tool.Name, err)
		}
		return res, out, nil
	})
}

// SDKLogger is l as the MCP SDK takes a logger, or nil — the SDK's own
// discarding default — when l is.
func SDKLogger(l *zap.Logger) *slog.Logger {
	if l == nil {
		return nil
	}
	return logger.Slog(l, "mcp-sdk")
}

// logToolOutcome writes the one line every tool call leaves, at the level its
// outcome deserves: a success at Info, a refusal that describes the request —
// a denial, a missing object, an argument the bridge refused — at Warn, and
// the platform failing the call at Error. The model is told only to try again
// on a failure, so its cause is only here; a call that never reached its
// plane is in no plane's log. Neither arguments nor results are logged: they
// carry capabilities and presigned URLs.
func logToolOutcome(ctx context.Context, tool string, res *mcpsdk.CallToolResult, err error, took time.Duration) {
	fields := []zap.Field{
		zap.String(fieldTool, tool),
		zap.String(fieldPlane, catalogAudience[tool]),
		zap.Int64(fieldTookMS, took.Milliseconds()),
	}
	log := logger.FromContext(ctx)
	switch {
	case err == nil && (res == nil || !res.IsError):
		log.Info(toolCalledMessage, fields...)
	case err == nil:
		log.Warn(toolRefusedMessage, fields...)
	case isServerFailure(err):
		log.Error(toolFailedMessage, append(fields, zap.String(fieldCode, connect.CodeOf(err).String()), zap.Error(err))...)
	default:
		log.Warn(toolRefusedMessage, append(fields, zap.String(fieldCode, connect.CodeOf(err).String()), zap.Error(err))...)
	}
}

// isServerFailure reports whether err is the platform failing a call rather
// than refusing it. An error that is not a Connect error is the bridge's own
// failure — a refusal the bridge makes carries a code (refused).
func isServerFailure(err error) bool {
	var ce *connect.Error
	return !errors.As(err, &ce) || serverFailure[ce.Code()]
}

// The lines a tool call leaves, by outcome.
const (
	toolCalledMessage  = "mcp tool call succeeded"
	toolRefusedMessage = "mcp tool call refused"
	toolFailedMessage  = "mcp tool call failed"
)

// The fields a tool call's line names it and its outcome by.
const (
	fieldTool   = "tool"
	fieldPlane  = "plane"
	fieldCode   = "code"
	fieldTookMS = "took_ms"
)

// serverFailure are the codes that report the platform failing a call rather
// than refusing it.
var serverFailure = map[connect.Code]bool{
	connect.CodeUnavailable: true, connect.CodeInternal: true, connect.CodeUnknown: true,
	connect.CodeDeadlineExceeded: true, connect.CodeDataLoss: true,
}

const (
	// ttlSecondsArg names the presign tools' lifetime argument in a refusal.
	ttlSecondsArg = "ttl_seconds"
)

// presignTTL is the URL lifetime tool's ttl_seconds asks for: nil when it
// names none, so the plane applies its default. A value a duration cannot
// hold is refused as an invalid argument naming the limit, rather than
// wrapping into a lifetime the agent did not send.
func presignTTL(seconds int64) (*durationpb.Duration, error) {
	if seconds <= 0 {
		return nil, nil
	}
	ttl, err := apiutil.TTLOf(ttlSecondsArg, seconds)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	return durationpb.New(ttl), nil
}

// jsonResult is the universal "Connect response → MCP tool result" adapter.
// An error from the Connect call becomes a tool result with isError set, its
// text from toolError; a successful payload lands as a single text-content
// block of indented JSON so the LLM can read fields by name.
//
// The JSON is protojson, the API's own JSON mapping, not encoding/json over
// the generated structs: that wrote a oneof as its Go wrapper, an enum as its
// number and an Any as base64 bytes, none of which a caller of the API ever
// sees.
func jsonResult[T any, PT interface {
	*T
	proto.Message
}](resp PT, err error) (*mcpsdk.CallToolResult, any, error) {
	if err != nil {
		return nil, nil, err
	}
	b, mErr := toolJSON.Marshal(resp)
	if mErr != nil {
		return nil, nil, fmt.Errorf("marshal response: %w", mErr)
	}
	// protojson's own multiline output varies its whitespace on purpose, so
	// the indentation is encoding/json's, over protojson's compact bytes.
	var out bytes.Buffer
	if iErr := json.Indent(&out, b, "", toolJSONIndent); iErr != nil {
		return nil, nil, fmt.Errorf("indent response: %w", iErr)
	}
	return &mcpsdk.CallToolResult{
		Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: out.String()}},
	}, nil, nil
}

// localResult is jsonResult for a result the bridge builds itself rather than
// one an API call returned: a Go type whose json tags are its contract.
func localResult(v any) (*mcpsdk.CallToolResult, any, error) {
	b, err := json.MarshalIndent(v, "", toolJSONIndent)
	if err != nil {
		return nil, nil, fmt.Errorf("marshal result: %w", err)
	}
	return &mcpsdk.CallToolResult{
		Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: string(b)}},
	}, nil, nil
}

// toolJSON is how a tool result is marshalled: field names as the .proto
// spells them, which is what the tools' own arguments use, and a zero scalar
// written rather than left out, so a usage of 0 reads as 0 and not as absent.
var toolJSON = protojson.MarshalOptions{UseProtoNames: true, EmitDefaultValues: true}

// toolJSONIndent is one level of a tool result's indentation.
const toolJSONIndent = "  "

// ─── Read-only tool argument types ──────────────────────────────────────────

type listBackendsArgs struct {
	PageSize int32 `json:"page_size,omitempty" jsonschema:"page size; default 50, max 1000"`
}
type listBucketsArgs struct {
	BackendID string `json:"backend_id,omitempty" jsonschema:"optional backend id; empty = all"`
	PageSize  int32  `json:"page_size,omitempty" jsonschema:"page size; default 50, max 1000"`
}
type listTenantsArgs struct {
	PageSize int32 `json:"page_size,omitempty" jsonschema:"page size; default 50, max 1000"`
}
type listCollectionsArgs struct {
	// `tenant_id_or_slug` accepted as input — the field name stays
	// `tenant_id` for MCP-client backwards compat, but the resolver
	// downstream (apiutil.ParseTenantNameRef) accepts both forms,
	// matching the UI's slug-first URL behaviour.
	TenantID string `json:"tenant_id" jsonschema:"tenant UUID or slug (e.g. 'platform')"`
	PageSize int32  `json:"page_size,omitempty" jsonschema:"page size; default 50, max 1000"`
}
type queryObjectsArgs struct {
	TenantID   string `json:"tenant_id" jsonschema:"tenant UUID or slug"`
	Collection string `json:"collection" jsonschema:"collection (namespace) name"`
	Filter     string `json:"filter,omitempty" jsonschema:"optional CEL filter, e.g. tags['type']=='invoice'"`
	PageSize   int32  `json:"page_size,omitempty" jsonschema:"page size; default 100, max 1000"`
	Prefix     string `json:"prefix,omitempty" jsonschema:"optional key prefix, e.g. invoices/2026/"`
	Delimiter  string `json:"delimiter,omitempty" jsonschema:"optional one-character delimiter, usually /: lists one folder level, with the folders below it in common_prefixes"`
}
type getQuotaArgs struct {
	Name string `json:"name" jsonschema:"Quota resource name (tenants/{tenant_id_or_slug}/quota | storageBackends/{b}/buckets/{n}/quota)"`
}
type validatePolicyArgs struct {
	CedarPolicy string `json:"cedar_policy" jsonschema:"Cedar policy text"`
}
type listVersionsArgs struct {
	ObjectName string `json:"object_name" jsonschema:"Object resource name (tenants/{tenant_id_or_slug}/collections/{ok}/objects/{id})"`
	PageSize   int32  `json:"page_size,omitempty" jsonschema:"page size; default 50, max 1000"`
}
type getVersionArgs struct {
	VersionName string `json:"version_name" jsonschema:".../objects/{id}/versions/{ver}"`
}
type getEffectivePolicyArgs struct {
	ResourceName string `json:"resource_name" jsonschema:"Any resource name; tenants/{tenant_id_or_slug}/collections/{ok} works for namespace-level"`
}
type listPolicyVersionsArgs struct {
	ResourceName string `json:"resource_name" jsonschema:"the policy layer: storageBackends/{b}, storageBackends/{b}/buckets/{n}, tenants/{t} or tenants/{t}/collections/{c}"`
	PageSize     int32  `json:"page_size,omitempty" jsonschema:"page size; default 50, max 200"`
	PageToken    string `json:"page_token,omitempty" jsonschema:"cursor from a previous response's page.next_page_token"`
}
type simulateAuthzArgs struct {
	PrincipalSubject  string   `json:"principal_subject" jsonschema:"subject (user_id or service-account ref)"`
	PrincipalTenantID string   `json:"principal_tenant_id,omitempty" jsonschema:"optional tenant UUID of the simulated principal; empty is a member of the resource's tenant, and another tenant's is allowed only with the platform.admin role"`
	PrincipalRoles    []string `json:"principal_roles,omitempty" jsonschema:"roles the simulated principal carries"`
	Action            string   `json:"action" jsonschema:"Cedar action name (e.g. PutObject, ManageBucket)"`
	ResourceName      string   `json:"resource_name" jsonschema:"Resource name to authorize against"`
}
type replayPolicyArgs struct {
	ResourceName string `json:"resource_name" jsonschema:"the policy layer the text would replace: tenants/{t}, tenants/{t}/collections/{c} or storageBackends/{b}/buckets/{n}"`
	CedarPolicy  string `json:"cedar_policy" jsonschema:"the candidate Cedar policy text of the whole layer; empty replays clearing it"`
	StartTime    string `json:"start_time,omitempty" jsonschema:"RFC 3339 start of the interval; empty is 7 days before its end"`
	EndTime      string `json:"end_time,omitempty" jsonschema:"RFC 3339 end of the interval; empty is now"`
}
type auditRecentArgs struct {
	PageSize int32  `json:"page_size,omitempty" jsonschema:"page size; default 50, max 200"`
	Filter   string `json:"filter,omitempty" jsonschema:"CEL filter over AuditLogEntry — fields: actor_subject, actor_tenant_id, actor_audience, action, resource_name, request_id, source_ip, relayed_by, user_agent, at, is_error"`
}

// getNameArgs is the canonical "fetch one resource by name" shape — used
// by every Get* tool below. Resource name format is service-specific
// and documented per tool.
type getNameArgs struct {
	Name string `json:"name" jsonschema:"resource name"`
}

// listChildrenArgs is the canonical "list under parent" shape for Get
// tools that take a parent + page size.
type listChildrenArgs struct {
	Parent    string `json:"parent,omitempty" jsonschema:"optional parent resource name"`
	PageSize  int32  `json:"page_size,omitempty" jsonschema:"page size; default 50, max 1000"`
	PageToken string `json:"page_token,omitempty" jsonschema:"cursor from a previous response's page.next_page_token"`
}

type listOperationsArgs struct {
	PageSize int32 `json:"page_size,omitempty" jsonschema:"page size; default 50, max 1000"`
}

type listPlatformOperationsArgs struct {
	PageSize  int32  `json:"page_size,omitempty" jsonschema:"page size; default 50, max 1000"`
	PageToken string `json:"page_token,omitempty" jsonschema:"cursor from a previous response's page.next_page_token"`
	Filter    string `json:"filter,omitempty" jsonschema:"optional CEL filter over Operation"`
}

type tenantIDArgs struct {
	TenantID string `json:"tenant_id" jsonschema:"tenant UUID"`
}

type budgetSummaryArgs struct {
	ThresholdPct    float64 `json:"threshold_pct,omitempty" jsonschema:"only tenants at or above this percentage of their budget, 0-100; 0 lists all"`
	UnlimitedOnly   bool    `json:"unlimited_only,omitempty" jsonschema:"only tenants with no budget cap"`
	ExcludeInactive bool    `json:"exclude_inactive,omitempty" jsonschema:"leave out suspended and deleted tenants"`
	Limit           int32   `json:"limit,omitempty" jsonschema:"maximum rows, up to 500; 0 is the server default"`
}

type billingPeriodArgs struct {
	TenantID    string `json:"tenant_id" jsonschema:"tenant UUID"`
	PeriodStart string `json:"period_start,omitempty" jsonschema:"RFC 3339 start of the period; empty is the server default"`
	PeriodEnd   string `json:"period_end,omitempty" jsonschema:"RFC 3339 end of the period; empty is now"`
}

type billingTimeSeriesArgs struct {
	billingPeriodArgs
	Granularity string `json:"granularity,omitempty" jsonschema:"bucket width: hour, day or week; empty is the server default"`
}

// optionalTimestamp parses an RFC 3339 tool argument. Empty means "let the
// server choose", which is how the RPC reads an absent timestamp.
func optionalTimestamp(field, v string) (*timestamppb.Timestamp, error) {
	if v == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return nil, refused("%s: want an RFC 3339 timestamp: %w", field, err)
	}
	return timestamppb.New(t), nil
}

// period parses both ends of a billing period.
func (a billingPeriodArgs) period() (start, end *timestamppb.Timestamp, err error) {
	if start, err = optionalTimestamp("period_start", a.PeriodStart); err != nil {
		return nil, nil, err
	}
	if end, err = optionalTimestamp("period_end", a.PeriodEnd); err != nil {
		return nil, nil, err
	}
	return start, end, nil
}

// ─── Read-only tool registration ────────────────────────────────────────────

func registerReadTools(s *mcpsdk.Server, c *Clients, filter *ToolFilter) {
	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_list_backends",
		Description: "List all storage backends. Read-only.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in listBackendsArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Backend.ListBackends(ctx, &adminv1.ListBackendsRequest{
			Page: &commonv1.PageRequest{PageSize: in.PageSize},
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_list_buckets",
		Description: "List buckets, optionally filtered to one storage backend.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in listBucketsArgs) (*mcpsdk.CallToolResult, any, error) {
		req := &adminv1.ListBucketsRequest{Page: &commonv1.PageRequest{PageSize: in.PageSize}}
		if in.BackendID != "" {
			req.Parent = "storageBackends/" + in.BackendID
		}
		return jsonResult(c.Bucket.ListBuckets(ctx, req))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_list_tenants",
		Description: "List all tenants. Platform-admin only.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in listTenantsArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Tenant.ListTenants(ctx, &adminv1.ListTenantsRequest{
			Page: &commonv1.PageRequest{PageSize: in.PageSize},
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_list_collections",
		Description: "List collections (logical namespaces) within a tenant.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in listCollectionsArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.OKey.ListCollections(ctx, &adminv1.ListCollectionsRequest{
			Parent: "tenants/" + in.TenantID,
			Page:   &commonv1.PageRequest{PageSize: in.PageSize},
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_query_objects",
		Description: "List objects within a collection, optionally filtered by CEL, or one folder level of it with prefix and delimiter.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in queryObjectsArgs) (*mcpsdk.CallToolResult, any, error) {
		parent := fmt.Sprintf("tenants/%s/collections/%s", in.TenantID, in.Collection)
		return jsonResult(c.Object.ListObjects(ctx, &datav1.ListObjectsRequest{
			Parent:    parent,
			Filter:    in.Filter,
			Page:      &commonv1.PageRequest{PageSize: in.PageSize},
			Prefix:    in.Prefix,
			Delimiter: in.Delimiter,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_get_quota",
		Description: "Inspect a tenant or bucket quota.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in getQuotaArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Quota.GetQuota(ctx, &adminv1.GetQuotaRequest{Name: in.Name}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_validate_policy",
		Description: "Type-check a Cedar policy against the Paladin schema.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in validatePolicyArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Policy.Validate(ctx, &adminv1.ValidateRequest{
			CedarPolicy: in.CedarPolicy,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_list_versions",
		Description: "List the version history of an object (newest first). Empty when bucket versioning is off.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in listVersionsArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Object.ListObjectVersions(ctx, &datav1.ListObjectVersionsRequest{
			Parent: in.ObjectName,
			Page:   &commonv1.PageRequest{PageSize: in.PageSize},
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_get_version",
		Description: "Fetch metadata for a specific object version.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in getVersionArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Object.GetObjectVersion(ctx, &datav1.GetObjectVersionRequest{
			Name: in.VersionName,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_get_effective_policy",
		Description: "Return the merged Cedar policy stack the engine compiles for a resource (tenant + collection layers).",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in getEffectivePolicyArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Policy.GetEffectivePolicy(ctx, &adminv1.GetEffectivePolicyRequest{
			ResourceName: in.ResourceName,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_list_policy_versions",
		Description: "List the texts one policy layer has held, newest first, with who wrote each and when: what changed before access began to be refused.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in listPolicyVersionsArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Policy.ListPolicyVersions(ctx, &adminv1.ListPolicyVersionsRequest{
			ResourceName: in.ResourceName,
			Page:         &commonv1.PageRequest{PageSize: in.PageSize, PageToken: in.PageToken},
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_simulate_authz",
		Description: "Dry-run authorization: would `principal_subject` (with the given roles) be allowed to perform `action` on `resource_name`?",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in simulateAuthzArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Policy.SimulateAuthz(ctx, &adminv1.SimulateAuthzRequest{
			PrincipalSubject:  in.PrincipalSubject,
			PrincipalTenantId: in.PrincipalTenantID,
			PrincipalRoles:    in.PrincipalRoles,
			Action:            in.Action,
			ResourceName:      in.ResourceName,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_replay_policy",
		Description: "Dry-run a policy change over the calls recorded in the last days: which callers would lose or gain access if `cedar_policy` replaced the layer, and which statement decides. Stores nothing. Read `coverage` before calling a change safe: a caller that made no recorded call is not listed.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in replayPolicyArgs) (*mcpsdk.CallToolResult, any, error) {
		start, err := optionalTimestamp("start_time", in.StartTime)
		if err != nil {
			return nil, nil, err
		}
		end, err := optionalTimestamp("end_time", in.EndTime)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(c.Policy.ReplayPolicy(ctx, &adminv1.ReplayPolicyRequest{
			ResourceName: in.ResourceName,
			CedarPolicy:  in.CedarPolicy,
			StartTime:    start,
			EndTime:      end,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_audit_recent",
		Description: "Fetch the most recent audit log entries.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in auditRecentArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Audit.ListAuditLog(ctx, &adminv1.ListAuditLogRequest{
			Page:   &commonv1.PageRequest{PageSize: in.PageSize},
			Filter: in.Filter,
		}))
	})

	// ─── Single-resource Get tools ─────────────────────────────────────
	// These complete the read surface that the List/Query tools imply:
	// once an agent sees a name in a list result, it can fetch that
	// specific record without having to filter the list again.

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_get_tenant",
		Description: "Fetch a single tenant by resource name.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in getNameArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Tenant.GetTenant(ctx, &adminv1.GetTenantRequest{Name: in.Name}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_get_bucket",
		Description: "Fetch a single bucket (storageBackends/{b}/buckets/{n}).",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in getNameArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Bucket.GetBucket(ctx, &adminv1.GetBucketRequest{Name: in.Name}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_get_collection",
		Description: "Fetch a single collection (tenants/{tenant_id_or_slug}/collections/{ok}).",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in getNameArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.OKey.GetCollection(ctx, &adminv1.GetCollectionRequest{Name: in.Name}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_get_object",
		Description: "Fetch object metadata (NOT the body — body is fetched via paladin_presign_download).",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in getNameArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Object.GetObject(ctx, &datav1.GetObjectRequest{Name: in.Name}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_lookup_object",
		Description: "Resolve an object by its human key within a collection (the inverse of having the object_id). Returns the same metadata as paladin_get_object.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in lookupObjectArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Object.LookupObject(ctx, &datav1.LookupObjectRequest{
			Parent: in.Parent,
			Key:    in.Key,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_count_objects",
		Description: "Count objects under a collection, optionally narrowed by a CEL filter. Cheaper than paging paladin_query_objects when only the total is needed.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in countObjectsArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Object.CountObjects(ctx, &datav1.CountObjectsRequest{
			Parent: in.Parent,
			Filter: in.Filter,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_get_object_tags",
		Description: "Read the tag map for a single object.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in getNameArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.ObjectTag.GetObjectTags(ctx, &datav1.GetObjectTagsRequest{Name: in.Name}))
	})

	// Subscription / operations introspection.

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_list_subscriptions",
		Description: "List event subscriptions, optionally for one bucket parent.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in listChildrenArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.EventSub.ListSubscriptions(ctx, &adminv1.ListSubscriptionsRequest{
			Parent: in.Parent,
			Page:   &commonv1.PageRequest{PageSize: in.PageSize},
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_get_subscription",
		Description: "Read a single event subscription by resource name.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in getNameArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.EventSub.GetSubscription(ctx, &adminv1.GetSubscriptionRequest{Name: in.Name}))
	})

	// CEL expression validator. Same trust posture as PolicyService.Validate
	// — admin audience, no DB, no audit. Lets the agent type-check a CEL
	// expression against a named Paladin schema (Object | Collection |
	// AuditLogEntry | EventEnvelope) before passing it into a list-RPC
	// query, lifecycle.match, or eventsub.filter.
	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_validate_cel",
		Description: "Compile-check a CEL expression against a Paladin schema. Returns {valid, message, line, column}. Empty expression always validates.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in validateCELArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.CEL.Validate(ctx, &adminv1.ValidateCELRequest{
			Schema:     in.Schema,
			Expression: in.Expression,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_list_operations",
		Description: "List long-running operations (BatchDelete / BatchCopy / …) for the active tenant.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in listOperationsArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.DataOperation.ListOperations(ctx, &datav1.ListOperationsRequest{
			Page: &commonv1.PageRequest{PageSize: in.PageSize},
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_get_operation",
		Description: "Fetch a single long-running operation (state + response payload).",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in getNameArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.DataOperation.GetOperation(ctx, &datav1.GetOperationRequest{Name: in.Name}))
	})

	// Tag / multipart read surface (data plane).

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_list_distinct_tags",
		Description: "List the distinct tag keys/values currently in use under a collection — useful before filtering or tagging. Keys are paged; a key with more values than the server cap comes back with truncated=true.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in listChildrenArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.ObjectTag.ListDistinctTags(ctx, &datav1.ListDistinctTagsRequest{
			Parent: in.Parent,
			Page:   &commonv1.PageRequest{PageSize: in.PageSize, PageToken: in.PageToken},
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_list_parts",
		Description: "List the parts uploaded so far for an in-progress multipart upload.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in listPartsArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Multipart.ListParts(ctx, &datav1.ListPartsRequest{
			ObjectName: in.ObjectName,
			UploadId:   in.UploadID,
			Page:       &commonv1.PageRequest{PageSize: in.PageSize},
		}))
	})

	// Admin discovery gaps.

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_get_audit_entry",
		Description: "Read a single audit-log entry by its id (the granular companion to paladin_audit_recent).",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in auditEntryArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Audit.GetAuditLogEntry(ctx, &adminv1.GetAuditLogEntryRequest{EntryId: in.EntryID}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_system_config",
		Description: "Read the platform's effective runtime configuration (admin-profile only; not exposed to agent_safe).",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, _ struct{}) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.System.GetConfig(ctx, &adminv1.GetConfigRequest{}))
	})

	// Budget, billing and platform operations — read-only.

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_get_tenant_budget",
		Description: "Read a tenant's capability budget: the cap, what has been spent this period, and the unit.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in tenantIDArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Budget.GetTenantBudget(ctx, &adminv1.GetTenantBudgetRequest{TenantId: in.TenantID}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_budget_summary",
		Description: "Summarise capability budgets across tenants, optionally only those near or over their cap (admin profile only).",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in budgetSummaryArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Budget.SummarizeTenantBudgets(ctx, &adminv1.SummarizeTenantBudgetsRequest{
			ThresholdPct:    in.ThresholdPct,
			UnlimitedOnly:   in.UnlimitedOnly,
			ExcludeInactive: in.ExcludeInactive,
			Page:            &commonv1.PageRequest{PageSize: in.Limit},
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_billing_summary",
		Description: "A tenant's charges over a period, totalled by operation (admin profile only).",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in billingPeriodArgs) (*mcpsdk.CallToolResult, any, error) {
		start, end, err := in.period()
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(c.Billing.GetTenantSummary(ctx, &adminv1.GetTenantSummaryRequest{
			TenantId: in.TenantID, PeriodStart: start, PeriodEnd: end,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_billing_timeseries",
		Description: "A tenant's charges over a period, bucketed by hour, day or week (admin profile only).",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in billingTimeSeriesArgs) (*mcpsdk.CallToolResult, any, error) {
		start, end, err := in.period()
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(c.Billing.GetTenantTimeSeries(ctx, &adminv1.GetTenantTimeSeriesRequest{
			TenantId: in.TenantID, PeriodStart: start, PeriodEnd: end, Granularity: in.Granularity,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_list_platform_operations",
		Description: "List platform-wide long-running operations — bucket provisioning, migrations between backends.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in listPlatformOperationsArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.PlatOp.ListOperations(ctx, &adminv1.ListOperationsRequest{
			Page:   &commonv1.PageRequest{PageSize: in.PageSize, PageToken: in.PageToken},
			Filter: in.Filter,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_get_platform_operation",
		Description: "Read one platform-wide long-running operation: state, progress and result.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in getNameArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.PlatOp.GetOperation(ctx, &adminv1.GetOperationRequest{Name: in.Name}))
	})
}

// ─── Mutating tool argument types ───────────────────────────────────────────

type createCollectionArgs struct {
	TenantID    string `json:"tenant_id" jsonschema:"tenant UUID or slug"`
	Collection  string `json:"collection" jsonschema:"collection path: kebab-case segments joined by '/' (e.g. 'assets-prod' or 'invoices/2026/q1')"`
	Bucket      string `json:"bucket" jsonschema:"bucket resource name (storageBackends/{b}/buckets/{n})"`
	DisplayName string `json:"display_name,omitempty" jsonschema:"optional display label"`
	CedarPolicy string `json:"cedar_policy,omitempty" jsonschema:"optional Cedar policy"`
}
type grantUserScopesArgs struct {
	UserName string   `json:"user_name" jsonschema:"tenants/{tenant_id_or_slug}/users/{u}"`
	Scopes   []string `json:"scopes,omitempty" jsonschema:"scope strings of form type:value (tenant:.., backend:.., bucket:.., collection:..) or '*'"`
}
type restoreVersionArgs struct {
	VersionName string `json:"version_name" jsonschema:".../objects/{id}/versions/{ver}, from paladin_list_versions"`
	// OCC guard on the PARENT object, not on the version being restored —
	// restoring changes what the object reads as.
	ResourceVersion string `json:"resource_version" jsonschema:"OCC guard; required — the PARENT object's resource_version, from a prior get/list"`
}
type deleteVersionArgs struct {
	VersionName string `json:"version_name" jsonschema:".../objects/{id}/versions/{ver}, from paladin_list_versions"`
	// OCC guard on the PARENT object, as for restoreVersionArgs.
	ResourceVersion  string `json:"resource_version" jsonschema:"OCC guard; required — the PARENT object's resource_version, from a prior get/list"`
	BypassGovernance bool   `json:"bypass_governance_retention,omitempty" jsonschema:"delete through a GOVERNANCE retention; needs the bypass role, and COMPLIANCE or a legal hold refuse it regardless"`
}
type createUserArgs struct {
	TenantID        string   `json:"tenant_id" jsonschema:"tenant UUID or slug"`
	Subject         string   `json:"subject" jsonschema:"login subject (email-style)"`
	DisplayName     string   `json:"display_name,omitempty" jsonschema:"display label"`
	InitialPassword string   `json:"initial_password" jsonschema:"≥12 chars; rotated by user on first login"`
	Roles           []string `json:"roles,omitempty" jsonschema:"roles to grant; e.g. tenant.user"`
}
type lifecycleRuleArg struct {
	ID              string `json:"id" jsonschema:"rule id (unique within bucket)"`
	Enabled         bool   `json:"enabled,omitempty" jsonschema:"whether the rule is active"`
	Match           string `json:"match,omitempty" jsonschema:"CEL filter (reserved)"`
	ExpirationAfter string `json:"expiration_after,omitempty" jsonschema:"Go duration; e.g. '720h' = 30 days; moves matching objects to the trash"`
	NoncurrentAfter string `json:"noncurrent_after,omitempty" jsonschema:"Go duration; deletes the versions noncurrent this long instead, with their bytes"`
	KeepNewest      uint32 `json:"keep_newest,omitempty" jsonschema:"with noncurrent_after: noncurrent versions kept regardless of age (at most 100)"`
}
type setLifecycleRulesArgs struct {
	BucketName      string             `json:"bucket_name" jsonschema:"Bucket resource name (storageBackends/{b}/buckets/{n})"`
	ResourceVersion string             `json:"resource_version" jsonschema:"OCC guard; required — take it from a prior GetBucket"`
	Rules           []lifecycleRuleArg `json:"rules,omitempty" jsonschema:"rule list; pass empty to clear all rules"`
}

// CEL validator args. Schema is one of the registered names exposed by
// internal/filter/cel.SchemaByName; the handler returns
// CodeInvalidArgument on anything else.
type validateCELArgs struct {
	Schema     string `json:"schema" jsonschema:"one of Object | Collection | AuditLogEntry | EventEnvelope"`
	Expression string `json:"expression,omitempty" jsonschema:"CEL source; empty validates as 'match all'"`
}

// EventSubscription mutating args. Sink is a discriminated union: only
// one of {http_url, kafka_brokers+kafka_topic, sqs_queue_url+sqs_region}
// should be populated per call. The CEL filter is validated server-side
// against EventEnvelope; empty = receive all events for the tenant but the
// opt-in classes (charges, refunds, the audit mirror).
type createSubscriptionArgs struct {
	TenantID string `json:"tenant_id" jsonschema:"tenant UUID or slug"`
	Filter   string `json:"filter,omitempty" jsonschema:"CEL filter against EventEnvelope; empty = all events except charges, refunds and paladin.audit.*"`
	Disabled bool   `json:"disabled,omitempty" jsonschema:"true to create in disabled state"`

	// HTTP sink
	HTTPURL         string `json:"http_url,omitempty" jsonschema:"HTTPS endpoint receiving signed POSTs"`
	HTTPSecretRef   string `json:"http_signing_secret_ref,omitempty" jsonschema:"Secret name holding the HMAC-SHA256 signing key; empty = unsigned"`
	HTTPMaxAttempts int32  `json:"http_max_attempts,omitempty" jsonschema:"retry cap; 1..10, defaults server-side when 0"`

	// Kafka sink
	KafkaBrokers string `json:"kafka_brokers,omitempty" jsonschema:"comma-separated bootstrap.servers"`
	KafkaTopic   string `json:"kafka_topic,omitempty" jsonschema:"topic name"`

	// SQS sink
	SQSQueueURL string `json:"sqs_queue_url,omitempty" jsonschema:"AWS SQS queue URL"`
	SQSRegion   string `json:"sqs_region,omitempty" jsonschema:"AWS region; e.g. us-east-1"`
}

// updateSubscriptionArgs reuses createSubscriptionArgs verbatim for the
// payload and adds Name + ResourceVersion for OCC.
type updateSubscriptionArgs struct {
	createSubscriptionArgs
	Name            string `json:"name" jsonschema:"tenants/{tenant_id_or_slug}/eventSubscriptions/{id}"`
	ResourceVersion string `json:"resource_version" jsonschema:"OCC guard; required — take it from a prior list/get"`
}

type deleteSubscriptionArgs struct {
	Name            string `json:"name" jsonschema:"tenants/{tenant_id_or_slug}/eventSubscriptions/{id}"`
	ResourceVersion string `json:"resource_version" jsonschema:"OCC guard; required — take it from a prior list/get"`
}

// setQuotaArgs names only the caps to change: an omitted cap keeps its value.
// Pointers, because 0 is a cap — one that allows nothing — and not "left
// out". Lifting a cap is its own list, never a number standing for "none".
type setQuotaArgs struct {
	Name                string   `json:"name" jsonschema:"Quota resource name"`
	MaxTotalBytes       *int64   `json:"max_total_bytes,omitempty" jsonschema:"hard cap on bytes stored; 0 allows none; omit to keep"`
	MaxObjectCount      *int64   `json:"max_object_count,omitempty" jsonschema:"hard cap on number of objects; 0 allows none; omit to keep"`
	MaxBytesPerDay      *int64   `json:"max_bytes_per_day,omitempty" jsonschema:"daily upload byte budget; 0 allows none; omit to keep"`
	MaxObjectsPerDay    *int64   `json:"max_objects_per_day,omitempty" jsonschema:"daily object-count budget; 0 allows none; omit to keep"`
	MaxShareLinksActive *int64   `json:"max_share_links_active,omitempty" jsonschema:"live share links a tenant may hold; tenant quotas only; 0 allows none; omit to keep"`
	Lift                []string `json:"lift,omitempty" jsonschema:"caps to remove: max_total_bytes, max_object_count, max_bytes_per_day, max_objects_per_day leave no limit; max_share_links_active returns to the deployment's default"`
}

// quotaNoRowVersion is SetQuota's resource_version for "no quota exists yet".
const quotaNoRowVersion = "0"

type auditExportArgs struct {
	Filter string `json:"filter,omitempty" jsonschema:"CEL filter over AuditLogEntry — fields: actor_subject, actor_tenant_id, actor_audience, action, resource_name, request_id, source_ip, relayed_by, user_agent, at, is_error"`
}

// ─── Mutating tool registration ─────────────────────────────────────────────

func registerWriteTools(s *mcpsdk.Server, c *Clients, filter *ToolFilter) {
	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_create_collection",
		Description: "Create a collection (logical namespace) under a tenant + bucket binding.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in createCollectionArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.OKey.CreateCollection(ctx, &adminv1.CreateCollectionRequest{
			Parent:     "tenants/" + in.TenantID,
			Collection: in.Collection,
			CollectionResource: &adminv1.Collection{
				DisplayName: in.DisplayName,
				Bucket:      in.Bucket,
				CedarPolicy: in.CedarPolicy,
			},
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_grant_user_scopes",
		Description: "Add scopes to a user (e.g. bucket:foo, collection:bar/baz).",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in grantUserScopesArgs) (*mcpsdk.CallToolResult, any, error) {
		scopes, err := stringScopesToProto(in.Scopes)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(c.Users.GrantScopes(ctx, &iamv1.GrantScopesRequest{
			Name:   in.UserName,
			Scopes: scopes,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_restore_version",
		Description: "Make an older version of an object, one with has_bytes, its current version again: the object then serves that version's bytes.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in restoreVersionArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Object.RestoreObjectVersion(ctx, &datav1.RestoreObjectVersionRequest{
			Name:            in.VersionName,
			ResourceVersion: in.ResourceVersion,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_delete_version",
		Description: "Delete one version of an object and its bytes, irrecoverably. Deleting the current version makes the newest remaining one current. The last version with bytes is deleted with paladin_delete_object.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in deleteVersionArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Object.DeleteObjectVersion(ctx, &datav1.DeleteObjectVersionRequest{
			Name:                      in.VersionName,
			ResourceVersion:           in.ResourceVersion,
			BypassGovernanceRetention: in.BypassGovernance,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_create_user",
		Description: "Create a new user under a tenant. Initial password is returned only via secret channels — do NOT echo it back to the LLM transcript.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in createUserArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Users.CreateUser(ctx, &iamv1.CreateUserRequest{
			Parent:          "tenants/" + in.TenantID,
			Subject:         in.Subject,
			DisplayName:     in.DisplayName,
			InitialPassword: in.InitialPassword,
			Roles:           in.Roles,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_set_lifecycle_rules",
		Description: "Replace bucket lifecycle rules: each either expires objects (expiration_after) or deletes noncurrent versions (noncurrent_after, keep_newest). Pass rules=[] to clear.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in setLifecycleRulesArgs) (*mcpsdk.CallToolResult, any, error) {
		pbRules, err := lifecycleRulesFromArgs(in.Rules)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(c.Bucket.SetLifecycleRules(ctx, &adminv1.SetLifecycleRulesRequest{
			Name:            in.BucketName,
			ResourceVersion: in.ResourceVersion,
			Rules:           pbRules,
		}))
	})

	// EventSubscription mutating surface. The Test variant is non-
	// destructive but lives next to the rest for cohesion. Create / Update
	// / Delete are gated as destructive — an agent that gets `ops=manage`
	// could redirect production webhooks if uncaught.
	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_create_subscription",
		Description: "Create an event subscription for a tenant. Sink is one of HTTP / Kafka / SQS. CEL filter is validated against EventEnvelope; empty = all events except charges, refunds and paladin.audit.*.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in createSubscriptionArgs) (*mcpsdk.CallToolResult, any, error) {
		sub, err := buildEventSubscription(in)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(c.EventSub.CreateSubscription(ctx, &adminv1.CreateSubscriptionRequest{
			Parent:       "tenants/" + in.TenantID,
			Subscription: sub,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_update_subscription",
		Description: "Replace filter / sink / disabled on an existing subscription — all three, so pass the current values of any you are not changing: an omitted filter matches every event and an omitted disabled enables the subscription. Resource name and resource_version from paladin_get_subscription.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in updateSubscriptionArgs) (*mcpsdk.CallToolResult, any, error) {
		sub, err := buildEventSubscription(in.createSubscriptionArgs)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(c.EventSub.UpdateSubscription(ctx, &adminv1.UpdateSubscriptionRequest{
			Name:            in.Name,
			ResourceVersion: in.ResourceVersion,
			UpdateMask:      &fieldmaskpb.FieldMask{Paths: []string{"filter", "sink", "disabled"}},
			Subscription:    sub,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_delete_subscription",
		Description: "Delete an event subscription. Existing in-flight deliveries continue; no events sent after this point.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in deleteSubscriptionArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.EventSub.DeleteSubscription(ctx, &adminv1.DeleteSubscriptionRequest{
			Name:            in.Name,
			ResourceVersion: in.ResourceVersion,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_test_subscription",
		Description: "Deliver a synthetic event to the configured sink. Returns {delivered, status_code, error_message}. Sends a real request to the sink: it changes nothing in Paladin, but the receiver acts on it.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in getNameArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.EventSub.TestSubscription(ctx, &adminv1.TestSubscriptionRequest{Name: in.Name}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_set_quota",
		Description: "Change tenant or bucket usage caps. Name only the caps to change; the others keep their values.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in setQuotaArgs) (*mcpsdk.CallToolResult, any, error) {
		// The version comes from a read; the caps from the call alone. The
		// plane changes exactly the caps the mask names, so the others keep
		// their values without being sent back.
		version := quotaNoRowVersion
		cur, err := c.Quota.GetQuota(ctx, &adminv1.GetQuotaRequest{Name: in.Name})
		switch {
		case err == nil:
			version = cur.GetResourceVersion()
		case connect.CodeOf(err) != connect.CodeNotFound:
			return nil, nil, err
		}
		q, paths, err := quotaChange(in)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(c.Quota.SetQuota(ctx, &adminv1.SetQuotaRequest{
			Name:            in.Name,
			ResourceVersion: version,
			UpdateMask:      &fieldmaskpb.FieldMask{Paths: paths},
			Quota:           q,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_audit_export",
		Description: "Export a point-in-time snapshot of audit-log entries (for SOC-2 / ISO-27001 evidence), newest first, in `entries`. Capped at 10k rows or 10 MiB — `truncated=true` signals the caller should narrow `filter`.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in auditExportArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Audit.ExportAuditLog(ctx, &adminv1.ExportAuditLogRequest{
			Filter: in.Filter,
		}))
	})

	// ─── Presign trio ──────────────────────────────────────────────────
	// Lets the agent move object bytes WITHOUT routing them through Paladin
	// itself. Flow:
	//
	//   paladin_upload_object(parent, key, content_type, size_hint) →
	//       { upload_url, headers, object_id }   (PENDING in DB)
	//   <agent uses HTTP-fetch / curl / equivalent to PUT bytes to S3>
	//   paladin_complete_object(name, etag, checksum)              → AVAILABLE
	//
	//   paladin_presign_download(name, ttl) → { url } → agent GETs from S3.
	//
	// Presign URLs already pass through Cedar + capability caveats on
	// issuance — agent without `ops=put` caveat is rejected before any
	// URL is minted. The TTL on the URL is bounded by cfg.Limits.Presign.

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_upload_object",
		Description: "Reserve a new object slot and return a presigned PUT URL. Agent uploads bytes directly to S3, then calls paladin_complete_object to promote the row to AVAILABLE. A key already taken answers a version_id when the bucket keeps versions or replace_existing is set; pass it to paladin_complete_object.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in uploadObjectArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Object.UploadObject(ctx, &datav1.UploadObjectRequest{
			Parent:            in.Parent,
			Key:               in.Key,
			ContentType:       in.ContentType,
			SizeHintBytes:     in.SizeBytes,
			ChecksumAlgorithm: checksumAlgorithm(in.ChecksumAlgo),
			ChecksumValue:     in.ChecksumValue,
			Metadata:          in.Metadata,
			Tags:              in.Tags,
			IdempotencyKey:    in.IdempotencyKey,
			ReplaceExisting:   in.ReplaceExisting,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_complete_object",
		Description: "Promote a PENDING object, or the new version paladin_upload_object answered a version_id for, to AVAILABLE after the agent finished its presigned PUT. Etag from the S3 response goes into `etag`; checksum is optional.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in completeObjectArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Object.CompleteObject(ctx, &datav1.CompleteObjectRequest{
			Name:          in.Name,
			VersionId:     in.VersionID,
			Etag:          in.Etag,
			ChecksumValue: in.ChecksumValue,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_presign_download",
		Description: "Issue a presigned GET URL for an existing AVAILABLE object. Agent fetches bytes directly from S3.",
	}, func(ctx context.Context, call *mcpsdk.CallToolRequest, in presignDownloadArgs) (*mcpsdk.CallToolResult, any, error) {
		req := &datav1.DownloadObjectRequest{
			Name:               in.Name,
			ContentDisposition: in.ContentDisposition,
			RequireEtagMatch:   in.RequireETagMatch,
			VersionId:          in.VersionID,
		}
		ttl, err := presignTTL(in.TtlSeconds)
		if err != nil {
			return nil, nil, err
		}
		req.Ttl = ttl
		resp, err := c.Object.DownloadObject(ctx, req)
		if err != nil {
			return jsonResult(resp, err)
		}
		// The URL alone: paladin_get_object answers the metadata.
		return jsonResult(&datav1.DownloadObjectResponse{DownloadUrl: resp.GetDownloadUrl()}, nil)
	})

	// ─── Share links ───────────────────────────────────────────────────
	// An agent lists and revokes links. Creating one publishes the object
	// outside the tenant, so paladin_create_share_link is in no profile but
	// admin. The URL, which holds the link's secret, is returned only by
	// create; the server keeps its hash.

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_list_share_links",
		Description: "List share links of a tenant, collection or object, newest first, optionally by state.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in listShareLinksArgs) (*mcpsdk.CallToolResult, any, error) {
		states, err := shareLinkStates(in.States)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(c.ShareLink.ListShareLinks(ctx, &datav1.ListShareLinksRequest{
			Parent:     in.Parent,
			Collection: in.Collection,
			Object:     in.Object,
			States:     states,
			Page:       &commonv1.PageRequest{PageSize: in.PageSize, PageToken: in.PageToken},
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_get_share_link",
		Description: "Read one share link: state, downloads so far, expiry. Never its URL.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in getNameArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.ShareLink.GetShareLink(ctx, &datav1.GetShareLinkRequest{Name: in.Name}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_revoke_share_link",
		Description: "Revoke a share link at once: its URL stops working, downloads in progress included. Revoking a revoked link changes nothing.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in getNameArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.ShareLink.RevokeShareLink(ctx, &datav1.RevokeShareLinkRequest{Name: in.Name}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_create_share_link",
		Description: "Create a share link: a URL anyone holding it downloads the object's current version through, without signing in. Needs exactly one of max_downloads and unlimited_downloads. The URL is shown only in this answer.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in createShareLinkArgs) (*mcpsdk.CallToolResult, any, error) {
		req, err := in.request()
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(c.ShareLink.CreateShareLink(ctx, req))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_set_object_tags",
		Description: "Replace the tag map on an existing object. Pass an empty `tags` map to clear all tags. Needs the object's current resource_version: read it with paladin_get_object first.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in setObjectTagsArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.ObjectTag.PutObjectTags(ctx, &datav1.PutObjectTagsRequest{
			Name:            in.Name,
			ResourceVersion: in.ResourceVersion,
			Tags:            in.Tags,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_delete_object",
		Description: "Delete an object. Default is a soft delete, recoverable with paladin_restore_object; set `permanent` to purge it irrecoverably. Locked objects refuse deletion unless the caller holds GOVERNANCE bypass.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in deleteObjectArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Object.DeleteObject(ctx, &datav1.DeleteObjectRequest{
			Name:            in.Name,
			ResourceVersion: in.ResourceVersion,
			Permanent:       in.Permanent,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_restore_object",
		Description: "Restore a soft-deleted object from the trash to available. Takes the object's current resource_version; paladin_batch_restore restores many at once.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in restoreObjectArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Object.RestoreObject(ctx, &datav1.RestoreObjectRequest{
			Name:            in.Name,
			ResourceVersion: in.ResourceVersion,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_copy_object",
		Description: "Server-side copy of an object to a destination collection + key. The source is left in place (use paladin_delete_object after for a move).",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in copyObjectArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Object.CopyObject(ctx, &datav1.CopyObjectRequest{
			SourceName:            in.SourceName,
			DestinationCollection: in.DestinationCollection,
			DestinationKey:        in.DestinationKey,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_batch_delete",
		Description: "Asynchronously delete many objects under one collection. Select either by explicit `names` (≤100) or a CEL `filter`. Returns a long-running Operation; poll it via paladin_get_operation.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in batchDeleteArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Batch.BatchDeleteObjects(ctx, &datav1.BatchDeleteObjectsRequest{
			Parent: in.Parent,
			Selector: &datav1.ObjectSelector{
				Names:  in.Names,
				Filter: in.Filter,
			},
			Permanent: in.Permanent,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_batch_copy",
		Description: "Asynchronously server-side-copy many objects into a destination collection. Select sources by `names` (≤100) or CEL `filter`; each copy is written at `destination_key_prefix` followed by its source's key (empty keeps the key). Returns an Operation; poll via paladin_get_operation.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in batchCopyArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Batch.BatchCopyObjects(ctx, &datav1.BatchCopyObjectsRequest{
			SourceParent: in.SourceParent,
			Selector: &datav1.ObjectSelector{
				Names:  in.Names,
				Filter: in.Filter,
			},
			DestinationCollection: in.DestinationCollection,
			DestinationKeyPrefix:  in.DestinationKeyPrefix,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_batch_restore",
		Description: "Asynchronously restore many soft-deleted objects under one collection. Select by `names` (≤100) or CEL `filter`. Returns an Operation; poll via paladin_get_operation.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in batchRestoreArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Batch.BatchRestoreObjects(ctx, &datav1.BatchRestoreObjectsRequest{
			Parent: in.Parent,
			Selector: &datav1.ObjectSelector{
				Names:  in.Names,
				Filter: in.Filter,
			},
		}))
	})

	// Object / tag metadata mutations (data plane).

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_update_object",
		Description: "Patch an object's mutable metadata. Only the fields named in `update_mask` are changed: metadata, tags and external_ref. The content type is fixed at upload. Does not touch the object body.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in updateObjectArgs) (*mcpsdk.CallToolResult, any, error) {
		if len(in.UpdateMask) == 0 {
			return nil, nil, errNothingToUpdate
		}
		req := &datav1.UpdateObjectRequest{
			Name:            in.Name,
			ResourceVersion: in.ResourceVersion,
			Metadata:        in.Metadata,
			Tags:            in.Tags,
			ExternalRef:     in.ExternalRef,
			UpdateMask:      &fieldmaskpb.FieldMask{Paths: in.UpdateMask},
		}
		return jsonResult(c.Object.UpdateObject(ctx, req))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_delete_object_tags",
		Description: "Remove specific tag keys from an object. Pass the keys to drop in `keys`; the rest are left intact. (Use paladin_set_object_tags with an empty map to clear all tags at once.)",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in deleteObjectTagsArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.ObjectTag.DeleteObjectTags(ctx, &datav1.DeleteObjectTagsRequest{
			Name:            in.Name,
			ResourceVersion: in.ResourceVersion,
			Keys:            in.Keys,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_batch_update_tags",
		Description: "Asynchronously merge (or, with `replace`, overwrite) a tag map across many objects under one collection. Select by `names` (≤100) or CEL `filter`. Returns an Operation; poll via paladin_get_operation.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in batchUpdateTagsArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Batch.BatchUpdateTags(ctx, &datav1.BatchUpdateTagsRequest{
			Parent: in.Parent,
			Selector: &datav1.ObjectSelector{
				Names:  in.Names,
				Filter: in.Filter,
			},
			Tags:    in.Tags,
			Replace: in.Replace,
		}))
	})

	// Upload-flow surface: single-shot re-sign + the multipart lifecycle.

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_regenerate_upload_url",
		Description: "Re-mint a presigned PUT URL for an object whose upload was initiated but not completed (e.g. the first URL expired). Does not create a new object.",
	}, func(ctx context.Context, call *mcpsdk.CallToolRequest, in regenerateUploadURLArgs) (*mcpsdk.CallToolResult, any, error) {
		ttl, err := presignTTL(in.TtlSeconds)
		if err != nil {
			return nil, nil, err
		}
		req := &datav1.RegenerateUploadUrlRequest{Name: in.Name, Ttl: ttl}
		return jsonResult(c.Presign.RegenerateUploadUrl(ctx, req))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_initiate_multipart_upload",
		Description: "Begin a multipart upload for a large object. Returns an upload_id + object name; presign each part with paladin_presign_part, then finalise with paladin_complete_multipart_upload.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in initiateMultipartArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Multipart.InitiateMultipartUpload(ctx, &datav1.InitiateMultipartUploadRequest{
			Parent:            in.Parent,
			Key:               in.Key,
			ContentType:       in.ContentType,
			SizeBytes:         in.SizeBytes,
			ChecksumAlgorithm: checksumAlgorithm(in.ChecksumAlgo),
			Metadata:          in.Metadata,
			Tags:              in.Tags,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_presign_part",
		Description: "Mint a presigned PUT URL for one part (1-based `part_number`) of an in-progress multipart upload. The agent PUTs the bytes to S3 and keeps the returned ETag for completion.",
	}, func(ctx context.Context, call *mcpsdk.CallToolRequest, in presignPartArgs) (*mcpsdk.CallToolResult, any, error) {
		req := &datav1.PresignPartRequest{
			ObjectName:    in.ObjectName,
			UploadId:      in.UploadID,
			PartNumber:    in.PartNumber,
			ChecksumValue: in.ChecksumValue,
		}
		ttl, err := presignTTL(in.TtlSeconds)
		if err != nil {
			return nil, nil, err
		}
		req.Ttl = ttl
		return jsonResult(c.Multipart.PresignPart(ctx, req))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_complete_multipart_upload",
		Description: "Finalise a multipart upload by committing the ordered part list (each {part_number, etag} from paladin_presign_part). Returns the committed Object.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in completeMultipartArgs) (*mcpsdk.CallToolResult, any, error) {
		parts := make([]*datav1.CompletedPart, 0, len(in.Parts))
		for _, p := range in.Parts {
			parts = append(parts, &datav1.CompletedPart{
				PartNumber:    p.PartNumber,
				Etag:          p.Etag,
				ChecksumValue: p.ChecksumValue,
			})
		}
		return jsonResult(c.Multipart.CompleteMultipartUpload(ctx, &datav1.CompleteMultipartUploadRequest{
			ObjectName: in.ObjectName,
			UploadId:   in.UploadID,
			Parts:      parts,
		}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_abort_multipart_upload",
		Description: "Abort an in-progress multipart upload and discard its uploaded parts. Safe — it never touches a committed object.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in abortMultipartArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Multipart.AbortMultipartUpload(ctx, &datav1.AbortMultipartUploadRequest{
			ObjectName: in.ObjectName,
			UploadId:   in.UploadID,
		}))
	})

	// Operation control (data plane) + quota maintenance (admin).

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_cancel_operation",
		Description: "Request cancellation of a running long-running operation (e.g. a batch job). Returns the operation's updated state.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in getNameArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.DataOperation.CancelOperation(ctx, &datav1.CancelOperationRequest{Name: in.Name}))
	})

	addTool(s, filter, &mcpsdk.Tool{
		Name:        "paladin_reset_usage",
		Description: "Reset the accumulated usage counters on a tenant- or bucket-scoped quota (admin-profile only). Does not change the quota limits.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in getNameArgs) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(c.Quota.ResetUsage(ctx, &adminv1.ResetUsageRequest{Name: in.Name}))
	})
}

// ─── Presign / tag mutating arg types ───────────────────────────────────────

type uploadObjectArgs struct {
	Parent         string            `json:"parent" jsonschema:"tenants/{tenant_id_or_slug}/collections/{ok}"`
	Key            string            `json:"key,omitempty" jsonschema:"object key under the namespace; empty = server uses the new object_id as key"`
	ContentType    string            `json:"content_type" jsonschema:"MIME type (e.g. application/pdf)"`
	SizeBytes      int64             `json:"size_bytes" jsonschema:"exact size in bytes; the upload URL accepts exactly this many"`
	ChecksumAlgo   string            `json:"checksum_algorithm,omitempty" jsonschema:"SHA256 (default), CRC32C or MD5"`
	ChecksumValue  string            `json:"checksum_value" jsonschema:"base64 of the body's digest under checksum_algorithm; signed into the upload URL"`
	Metadata       map[string]string `json:"metadata,omitempty"`
	Tags           map[string]string `json:"tags,omitempty"`
	IdempotencyKey string            `json:"idempotency_key,omitempty" jsonschema:"replay-safe key — same value returns the cached response"`
	// ReplaceExisting asks for UploadObjectRequest.replace_existing.
	ReplaceExisting bool `json:"replace_existing,omitempty" jsonschema:"replace the object at key in a bucket with versioning off: its bytes are deleted on completion; needs delete permission and refuses a locked object"`
}
type completeObjectArgs struct {
	Name          string `json:"name" jsonschema:"tenants/{tenant_id_or_slug}/collections/{ok}/objects/{id}"`
	VersionID     string `json:"version_id,omitempty" jsonschema:"the version_id paladin_upload_object answered, when it answered one; without it a new version is not completed"`
	Etag          string `json:"etag" jsonschema:"etag the S3 endpoint returned on the PUT"`
	ChecksumValue string `json:"checksum_value,omitempty" jsonschema:"base64 checksum of the uploaded body; refused if it differs from the one the object was registered with"`
}
type presignDownloadArgs struct {
	Name               string `json:"name" jsonschema:"object resource name"`
	TtlSeconds         int64  `json:"ttl_seconds,omitempty" jsonschema:"optional; defaults to limits.presign.get_ttl, refused above limits.presign.max_ttl"`
	ContentDisposition string `json:"content_disposition,omitempty" jsonschema:"e.g. 'attachment; filename=\"report.pdf\"' to force browser download"`
	RequireETagMatch   bool   `json:"require_etag_match,omitempty" jsonschema:"bind the URL to the object's current ETag; the caller must send the If-Match header it returns"`
	VersionID          string `json:"version_id,omitempty" jsonschema:"optional: the version to read, from paladin_list_versions; empty reads the current one"`
}
type listShareLinksArgs struct {
	Parent     string   `json:"parent" jsonschema:"tenants/{tenant_id}"`
	Collection string   `json:"collection,omitempty" jsonschema:"optional: only links to objects of this collection (tenants/{t}/collections/{c})"`
	Object     string   `json:"object,omitempty" jsonschema:"optional: only links to this object"`
	States     []string `json:"states,omitempty" jsonschema:"optional: ACTIVE, EXPIRED, EXHAUSTED, REVOKED or ORPHANED"`
	PageSize   int32    `json:"page_size,omitempty"`
	PageToken  string   `json:"page_token,omitempty"`
}
type createShareLinkArgs struct {
	Object             string   `json:"object" jsonschema:"object resource name"`
	TtlSeconds         int64    `json:"ttl_seconds" jsonschema:"how long the link works; refused above limits.share.max_ttl"`
	MaxDownloads       int64    `json:"max_downloads,omitempty" jsonschema:"downloads the link serves; give this or unlimited_downloads"`
	UnlimitedDownloads bool     `json:"unlimited_downloads,omitempty" jsonschema:"no download ceiling; give this or max_downloads"`
	Inline             bool     `json:"inline,omitempty" jsonschema:"show in the browser instead of saving; refused for types a browser runs"`
	SourceIPCIDR       []string `json:"source_ip_cidr,omitempty" jsonschema:"optional: only these client networks may download"`
	Note               string   `json:"note,omitempty" jsonschema:"optional note for whoever lists the links"`
}

func (in createShareLinkArgs) request() (*datav1.CreateShareLinkRequest, error) {
	if in.TtlSeconds <= 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, "ttl_seconds must be positive")
	}
	if (in.MaxDownloads > 0) == in.UnlimitedDownloads {
		return nil, connect.NewError(connect.CodeInvalidArgument, "give exactly one of max_downloads and unlimited_downloads")
	}
	req := &datav1.CreateShareLinkRequest{
		Object:       in.Object,
		Ttl:          durationpb.New(time.Duration(in.TtlSeconds) * time.Second),
		SourceIpCidr: in.SourceIPCIDR,
		Note:         in.Note,
	}
	if in.UnlimitedDownloads {
		req.DownloadCeiling = &datav1.CreateShareLinkRequest_UnlimitedDownloads{UnlimitedDownloads: true}
	} else {
		req.DownloadCeiling = &datav1.CreateShareLinkRequest_MaxDownloads{MaxDownloads: in.MaxDownloads}
	}
	if in.Inline {
		req.ContentDisposition = datav1.ShareLinkContentDisposition_SHARE_LINK_CONTENT_DISPOSITION_INLINE
	}
	return req, nil
}

// shareLinkStates reads state names, with or without the enum's prefix.
func shareLinkStates(names []string) ([]datav1.ShareLinkState, error) {
	const prefix = "SHARE_LINK_STATE_"
	out := make([]datav1.ShareLinkState, 0, len(names))
	for _, n := range names {
		n = strings.ToUpper(strings.TrimSpace(n))
		v, ok := datav1.ShareLinkState_value[prefix+strings.TrimPrefix(n, prefix)]
		if !ok || v == 0 {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Sprintf("unknown share link state %q", n))
		}
		out = append(out, datav1.ShareLinkState(v))
	}
	return out, nil
}

type setObjectTagsArgs struct {
	Name            string            `json:"name" jsonschema:"object resource name"`
	ResourceVersion string            `json:"resource_version" jsonschema:"OCC guard; required — take it from a prior list/get"`
	Tags            map[string]string `json:"tags" jsonschema:"replacement tag map; empty = clear"`
}
type deleteObjectArgs struct {
	Name            string `json:"name" jsonschema:"object resource name"`
	ResourceVersion string `json:"resource_version" jsonschema:"optimistic-concurrency token; required — take it from a prior list/get"`
	Permanent       bool   `json:"permanent,omitempty" jsonschema:"true = irrecoverable purge; default false = soft delete"`
}
type restoreObjectArgs struct {
	Name            string `json:"name" jsonschema:"resource name of the soft-deleted object"`
	ResourceVersion string `json:"resource_version" jsonschema:"optimistic-concurrency token; required — take it from a prior get or trash listing"`
}
type copyObjectArgs struct {
	SourceName            string `json:"source_name" jsonschema:"source object resource name"`
	DestinationCollection string `json:"destination_collection" jsonschema:"destination Collection resource name (tenants/{t}/collections/{ok})"`
	DestinationKey        string `json:"destination_key" jsonschema:"destination key (path) under that collection"`
}
type batchDeleteArgs struct {
	Parent    string   `json:"parent" jsonschema:"tenants/{tenant_id_or_slug}/collections/{ok}"`
	Names     []string `json:"names,omitempty" jsonschema:"explicit object resource names; ≤100. Use filter for larger sets."`
	Filter    string   `json:"filter,omitempty" jsonschema:"CEL filter over Object instead of names: the collection's live objects it matches when the batch is accepted, up to one batch's limit"`
	Permanent bool     `json:"permanent,omitempty" jsonschema:"true = irrecoverable purge; default false = soft delete"`
}
type batchCopyArgs struct {
	SourceParent          string   `json:"source_parent" jsonschema:"source Collection: tenants/{tenant_id_or_slug}/collections/{ok}"`
	Names                 []string `json:"names,omitempty" jsonschema:"explicit source object resource names; ≤100. Use filter for larger sets."`
	Filter                string   `json:"filter,omitempty" jsonschema:"CEL filter over Object instead of names: the source collection's live objects it matches when the batch is accepted, up to one batch's limit"`
	DestinationCollection string   `json:"destination_collection" jsonschema:"destination Collection resource name"`
	DestinationKeyPrefix  string   `json:"destination_key_prefix,omitempty" jsonschema:"prefix put before each source key to name its copy, e.g. backup/2026/; empty keeps the key"`
}
type batchRestoreArgs struct {
	Parent string   `json:"parent" jsonschema:"tenants/{tenant_id_or_slug}/collections/{ok}"`
	Names  []string `json:"names,omitempty" jsonschema:"explicit object resource names; ≤100. Use filter for larger sets."`
	Filter string   `json:"filter,omitempty" jsonschema:"CEL filter over Object instead of names: the collection's trashed objects it matches when the batch is accepted, up to one batch's limit"`
}
type lookupObjectArgs struct {
	Parent string `json:"parent" jsonschema:"collection the key lives under: tenants/{tenant_id_or_slug}/collections/{ok}"`
	Key    string `json:"key" jsonschema:"the object's human key (path) within that collection"`
}
type countObjectsArgs struct {
	Parent string `json:"parent" jsonschema:"tenants/{tenant_id_or_slug}/collections/{ok}"`
	Filter string `json:"filter,omitempty" jsonschema:"optional CEL filter over Object"`
}

// ─── Coverage-fill arg types (ADR/BACKLOG: MCP tool-coverage gaps) ───────────

type updateObjectArgs struct {
	Name            string            `json:"name" jsonschema:"object resource name"`
	ResourceVersion string            `json:"resource_version" jsonschema:"OCC guard; required — take it from a prior list/get"`
	UpdateMask      []string          `json:"update_mask" jsonschema:"field paths to change, one or more of metadata, tags, external_ref"`
	Metadata        map[string]string `json:"metadata,omitempty" jsonschema:"replacement user metadata"`
	Tags            map[string]string `json:"tags,omitempty" jsonschema:"replacement tag map"`
	ExternalRef     string            `json:"external_ref,omitempty" jsonschema:"replacement external reference"`
}
type deleteObjectTagsArgs struct {
	Name            string   `json:"name" jsonschema:"object resource name"`
	ResourceVersion string   `json:"resource_version" jsonschema:"OCC guard; required — take it from a prior list/get"`
	Keys            []string `json:"keys" jsonschema:"tag keys to remove; others are left intact"`
}
type batchUpdateTagsArgs struct {
	Parent  string            `json:"parent" jsonschema:"tenants/{tenant_id_or_slug}/collections/{ok}"`
	Names   []string          `json:"names,omitempty" jsonschema:"explicit object resource names; ≤100. Use filter for larger sets."`
	Filter  string            `json:"filter,omitempty" jsonschema:"CEL filter over Object instead of names: the collection's live objects it matches when the batch is accepted, up to one batch's limit"`
	Tags    map[string]string `json:"tags" jsonschema:"tag map to apply to each selected object"`
	Replace bool              `json:"replace,omitempty" jsonschema:"true = overwrite the whole tag map; default false = merge"`
}
type regenerateUploadURLArgs struct {
	Name       string `json:"name" jsonschema:"object resource name of the pending (not-yet-completed) upload"`
	TtlSeconds int64  `json:"ttl_seconds,omitempty" jsonschema:"optional; defaults to limits.presign.put_ttl, refused above limits.presign.max_ttl"`
}
type initiateMultipartArgs struct {
	Parent       string            `json:"parent" jsonschema:"tenants/{tenant_id_or_slug}/collections/{ok}"`
	Key          string            `json:"key,omitempty" jsonschema:"object key under the namespace; empty = server uses the new object_id as key"`
	ContentType  string            `json:"content_type" jsonschema:"MIME type (e.g. application/octet-stream)"`
	SizeBytes    int64             `json:"size_bytes" jsonschema:"exact total size in bytes; fixes every part's length"`
	ChecksumAlgo string            `json:"checksum_algorithm,omitempty" jsonschema:"SHA256 (default), CRC32C or MD5; every part is checksummed with it"`
	Metadata     map[string]string `json:"metadata,omitempty"`
	Tags         map[string]string `json:"tags,omitempty"`
}
type presignPartArgs struct {
	ObjectName    string `json:"object_name" jsonschema:"object resource name returned by paladin_initiate_multipart_upload"`
	UploadID      string `json:"upload_id" jsonschema:"upload id from paladin_initiate_multipart_upload"`
	PartNumber    int32  `json:"part_number" jsonschema:"1-based part index"`
	ChecksumValue string `json:"checksum_value" jsonschema:"base64 of this part's digest under the upload's checksum_algorithm; signed into the part URL"`
	TtlSeconds    int64  `json:"ttl_seconds,omitempty" jsonschema:"optional; defaults to limits.presign.part_ttl, refused above limits.presign.max_ttl"`
}
type completedPartArg struct {
	PartNumber    int32  `json:"part_number" jsonschema:"1-based part index"`
	Etag          string `json:"etag" jsonschema:"ETag the S3 endpoint returned on the part PUT"`
	ChecksumValue string `json:"checksum_value" jsonschema:"base64 checksum the part was presigned with"`
}
type completeMultipartArgs struct {
	ObjectName string             `json:"object_name" jsonschema:"object resource name returned by paladin_initiate_multipart_upload"`
	UploadID   string             `json:"upload_id" jsonschema:"upload id from paladin_initiate_multipart_upload"`
	Parts      []completedPartArg `json:"parts" jsonschema:"ordered list of uploaded parts"`
}
type abortMultipartArgs struct {
	ObjectName string `json:"object_name" jsonschema:"object resource name returned by paladin_initiate_multipart_upload"`
	UploadID   string `json:"upload_id" jsonschema:"upload id from paladin_initiate_multipart_upload"`
}
type listPartsArgs struct {
	ObjectName string `json:"object_name" jsonschema:"object resource name of the in-progress multipart upload"`
	UploadID   string `json:"upload_id" jsonschema:"upload id from paladin_initiate_multipart_upload"`
	PageSize   int32  `json:"page_size,omitempty" jsonschema:"page size; default 50, max 1000"`
}
type auditEntryArgs struct {
	EntryID string `json:"entry_id" jsonschema:"audit-log entry id"`
}

// ─── Resources ──────────────────────────────────────────────────────────────

// registerResources exposes each resource only when the profile allows the
// tool that reads the same data: a resource is another door to it, and a
// profile that withholds paladin_list_tenants must not list tenants here.
func registerResources(s *mcpsdk.Server, c *Clients, filter *ToolFilter) {
	addJSONResource(s, filter, "paladin_list_backends", "paladin://backends", "Storage backends", "All registered storage backends as JSON.",
		func(ctx context.Context) (any, error) {
			r, err := c.Backend.ListBackends(ctx, &adminv1.ListBackendsRequest{
				Page: &commonv1.PageRequest{PageSize: 200},
			})
			if err != nil {
				return nil, err
			}
			return r, nil
		})
	addJSONResource(s, filter, "paladin_list_buckets", "paladin://buckets", "Buckets", "All buckets across all backends.",
		func(ctx context.Context) (any, error) {
			r, err := c.Bucket.ListBuckets(ctx, &adminv1.ListBucketsRequest{
				Page: &commonv1.PageRequest{PageSize: 200},
			})
			if err != nil {
				return nil, err
			}
			return r, nil
		})
	addJSONResource(s, filter, "paladin_list_tenants", "paladin://tenants", "Tenants", "All tenants.",
		func(ctx context.Context) (any, error) {
			r, err := c.Tenant.ListTenants(ctx, &adminv1.ListTenantsRequest{
				Page: &commonv1.PageRequest{PageSize: 200},
			})
			if err != nil {
				return nil, err
			}
			return r, nil
		})
}

func addJSONResource(s *mcpsdk.Server, filter *ToolFilter, tool, uri, name, desc string, fetch func(ctx context.Context) (any, error)) {
	if filter != nil && !filter.Allow(tool) {
		return
	}
	s.AddResource(&mcpsdk.Resource{
		URI:         uri,
		Name:        name,
		Description: desc,
		MIMEType:    "application/json",
	}, func(ctx context.Context, req *mcpsdk.ReadResourceRequest) (*mcpsdk.ReadResourceResult, error) {
		v, err := fetch(withRequestCredentials(ctx, req.Extra))
		if err != nil {
			return nil, err
		}
		b, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return nil, err
		}
		return &mcpsdk.ReadResourceResult{
			Contents: []*mcpsdk.ResourceContents{{
				URI:      req.Params.URI,
				MIMEType: "application/json",
				Text:     string(b),
			}},
		}, nil
	})
}

// ─── Prompts ────────────────────────────────────────────────────────────────

// registerPrompts adds a prompt only when the profile allows every tool it
// tells the model to call; a prompt naming a tool the session cannot see
// sends the model after something that does not exist.
func registerPrompts(s *mcpsdk.Server, filter *ToolFilter) {
	allowed := func(tools ...string) bool {
		for _, t := range tools {
			if filter != nil && !filter.Allow(t) {
				return false
			}
		}
		return true
	}
	if allowed("paladin_list_collections", "paladin_get_effective_policy") {
		s.AddPrompt(&mcpsdk.Prompt{
			Name:        "audit_access_for_tenant",
			Description: "Audit who has access to what within a tenant.",
			Arguments: []*mcpsdk.PromptArgument{
				{Name: "tenant_id", Description: "tenant UUID or slug", Required: true},
			},
		}, func(_ context.Context, req *mcpsdk.GetPromptRequest) (*mcpsdk.GetPromptResult, error) {
			t := req.Params.Arguments["tenant_id"]
			if t == "" {
				return nil, refused("tenant_id required")
			}
			return &mcpsdk.GetPromptResult{
				Messages: []*mcpsdk.PromptMessage{{
					Role: "user",
					Content: &mcpsdk.TextContent{Text: fmt.Sprintf(
						"Audit access for tenant %s.\n"+
							"1) Use paladin_list_collections to enumerate the namespaces.\n"+
							"2) For each, read its merged Cedar policy with paladin_get_effective_policy.\n"+
							"3) Identify which user_ids hold scopes that match.\n"+
							"4) Summarise findings with concrete principal→action→resource bindings.\n",
						t,
					)},
				}},
			}, nil
		})
	}

	if allowed("paladin_list_backends") {
		s.AddPrompt(&mcpsdk.Prompt{
			Name:        "rotate_backend_credentials",
			Description: "Plan a credential rotation for a storage backend.",
			Arguments: []*mcpsdk.PromptArgument{
				{Name: "backend_id", Description: "backend id to rotate", Required: true},
			},
		}, func(_ context.Context, req *mcpsdk.GetPromptRequest) (*mcpsdk.GetPromptResult, error) {
			b := req.Params.Arguments["backend_id"]
			if b == "" {
				return nil, refused("backend_id required")
			}
			return &mcpsdk.GetPromptResult{
				Messages: []*mcpsdk.PromptMessage{{
					Role: "user",
					Content: &mcpsdk.TextContent{Text: fmt.Sprintf(
						"Plan a safe credential rotation for backend %s.\n"+
							"Steps to consider:\n"+
							"  • Read the backend's current settings with paladin_list_backends.\n"+
							"  • Confirm the new secret_ref is provisioned in the secret manager.\n"+
							"  • The rotation itself and the reachability test are operator actions:\n"+
							"    the console's backend page, or the admin API's RotateCredentials and TestBackend.\n"+
							"  • Decide a grace_period that exceeds the max presign TTL in use.\n"+
							"  • Flag any presigned URLs minted before rotation that may break.\n",
						b,
					)},
				}},
			}, nil
		})
	}
}

// stringScopesToProto decodes "type:value" strings into commonv1.Scope. The
// LLM-friendly text form keeps the tool input flat — no nested object array.
func stringScopesToProto(in []string) ([]*commonv1.Scope, error) {
	out := make([]*commonv1.Scope, 0, len(in))
	for _, s := range in {
		if s == "" {
			continue
		}
		var sc commonv1.Scope
		if s == "*" {
			sc.Value = "*"
			out = append(out, &sc)
			continue
		}
		idx := -1
		for i := 0; i < len(s); i++ {
			if s[i] == ':' {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil, refused("scope %q must be type:value", s)
		}
		switch s[:idx] {
		case "tenant":
			sc.Type = commonv1.ScopeType_SCOPE_TYPE_TENANT
		case "backend":
			sc.Type = commonv1.ScopeType_SCOPE_TYPE_BACKEND
		case "bucket":
			sc.Type = commonv1.ScopeType_SCOPE_TYPE_BUCKET
		case "collection":
			sc.Type = commonv1.ScopeType_SCOPE_TYPE_OBJECT_KEY
		default:
			return nil, refused("unknown scope type %q", s[:idx])
		}
		sc.Value = s[idx+1:]
		out = append(out, &sc)
	}
	return out, nil
}

// buildEventSubscription assembles an *adminv1.EventSubscription from the
// flat MCP arg shape. The sink is a discriminated union — exactly one of
// {http_url, kafka_*, sqs_*} must be set; the helper rejects the call
// otherwise, so a malformed agent request fails before reaching the
// admin handler. Used by both create and update tools.
func buildEventSubscription(in createSubscriptionArgs) (*adminv1.EventSubscription, error) {
	hasHTTP := in.HTTPURL != ""
	hasKafka := in.KafkaBrokers != "" || in.KafkaTopic != ""
	hasSQS := in.SQSQueueURL != "" || in.SQSRegion != ""
	count := 0
	if hasHTTP {
		count++
	}
	if hasKafka {
		count++
	}
	if hasSQS {
		count++
	}
	if count != 1 {
		return nil, refused("exactly one sink required (http_url | kafka_* | sqs_*); got %d configured", count)
	}
	sink := &adminv1.EventSink{}
	switch {
	case hasHTTP:
		sink.Target = &adminv1.EventSink_Http{Http: &adminv1.HttpSink{
			Url:              in.HTTPURL,
			SigningSecretRef: in.HTTPSecretRef,
			MaxAttempts:      in.HTTPMaxAttempts,
		}}
	case hasKafka:
		if in.KafkaBrokers == "" || in.KafkaTopic == "" {
			return nil, refused("kafka sink requires both kafka_brokers and kafka_topic")
		}
		sink.Target = &adminv1.EventSink_Kafka{Kafka: &adminv1.KafkaSink{
			Brokers: in.KafkaBrokers,
			Topic:   in.KafkaTopic,
		}}
	case hasSQS:
		if in.SQSQueueURL == "" || in.SQSRegion == "" {
			return nil, refused("sqs sink requires both sqs_queue_url and sqs_region")
		}
		sink.Target = &adminv1.EventSink_Sqs{Sqs: &adminv1.SqsSink{
			QueueUrl: in.SQSQueueURL,
			Region:   in.SQSRegion,
		}}
	}
	return &adminv1.EventSubscription{
		TenantId: in.TenantID,
		Filter:   in.Filter,
		Sink:     sink,
		Disabled: in.Disabled,
	}, nil
}

// checksumAlgorithm maps a tool's algorithm name onto the API enum; an empty
// name is SHA256, the data plane's default.
func checksumAlgorithm(name string) commonv1.ChecksumAlgorithm {
	switch strings.ToUpper(name) {
	case checksum.CRC32C:
		return commonv1.ChecksumAlgorithm_CHECKSUM_ALGORITHM_CRC32C
	case checksum.MD5:
		return commonv1.ChecksumAlgorithm_CHECKSUM_ALGORITHM_MD5
	}
	return commonv1.ChecksumAlgorithm_CHECKSUM_ALGORITHM_SHA256
}

// The caps paladin_set_quota may set or lift, as SetQuotaRequest's
// update_mask spells them.
const (
	quotaCapTotalBytes    = "max_total_bytes"
	quotaCapObjectCount   = "max_object_count"
	quotaCapBytesPerDay   = "max_bytes_per_day"
	quotaCapObjectsPerDay = "max_objects_per_day"
	quotaCapShareLinks    = "max_share_links_active"
)

// quotaChange is the quota and update mask paladin_set_quota sends: each cap
// in is set to its value, and each cap in.Lift names is masked and left
// absent, which lifts it. A cap both set and lifted, a name that is not a
// cap, or a call that changes nothing is refused.
func quotaChange(in setQuotaArgs) (*adminv1.Quota, []string, error) {
	q := &adminv1.Quota{
		MaxTotalBytes:       in.MaxTotalBytes,
		MaxObjectCount:      in.MaxObjectCount,
		MaxBytesPerDay:      in.MaxBytesPerDay,
		MaxObjectsPerDay:    in.MaxObjectsPerDay,
		MaxShareLinksActive: in.MaxShareLinksActive,
	}
	set := map[string]bool{
		quotaCapTotalBytes:    in.MaxTotalBytes != nil,
		quotaCapObjectCount:   in.MaxObjectCount != nil,
		quotaCapBytesPerDay:   in.MaxBytesPerDay != nil,
		quotaCapObjectsPerDay: in.MaxObjectsPerDay != nil,
		quotaCapShareLinks:    in.MaxShareLinksActive != nil,
	}
	var paths []string
	for _, path := range []string{quotaCapTotalBytes, quotaCapObjectCount, quotaCapBytesPerDay, quotaCapObjectsPerDay, quotaCapShareLinks} {
		if set[path] {
			paths = append(paths, path)
		}
	}
	for _, path := range in.Lift {
		isSet, isCap := set[path]
		switch {
		case !isCap:
			return nil, nil, refused("lift: %q is not a quota cap", path)
		case isSet:
			return nil, nil, refused("lift: %q is also given a value", path)
		}
		paths = append(paths, path)
	}
	if len(paths) == 0 {
		return nil, nil, refused("name at least one cap to set or lift")
	}
	return q, paths, nil
}

// forwardingRequestID is httpc sending each call's request id to the plane,
// so the plane's line for a call and the bridge's carry the same id.
func forwardingRequestID(httpc *http.Client) *http.Client {
	out := *httpc
	next := out.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	out.Transport = requestIDTransport{next: next}
	return &out
}

// requestIDTransport sets the request id of a request's context as its
// X-Request-Id, unless the request already names one.
type requestIDTransport struct {
	next http.RoundTripper
}

func (t requestIDTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	id := reqctx.RequestID(r.Context(), "")
	if id == "" || r.Header.Get(reqctx.HeaderRequestID) != "" {
		return t.next.RoundTrip(r)
	}
	r = r.Clone(r.Context())
	r.Header.Set(reqctx.HeaderRequestID, id)
	return t.next.RoundTrip(r)
}

// lifecycleRulesFromArgs builds the rules a tool call names, each with
// exactly one action: expiration_after or noncurrent_after.
func lifecycleRulesFromArgs(args []lifecycleRuleArg) ([]*adminv1.LifecycleRule, error) {
	out := make([]*adminv1.LifecycleRule, 0, len(args))
	for _, r := range args {
		rule := &adminv1.LifecycleRule{Id: r.ID, Enabled: r.Enabled, Match: r.Match}
		switch {
		case r.ExpirationAfter != "" && r.NoncurrentAfter != "":
			return nil, refused("rule %q: expiration_after and noncurrent_after are two rules", r.ID)
		case r.ExpirationAfter != "":
			dur, err := time.ParseDuration(r.ExpirationAfter)
			if err != nil {
				return nil, refused("rule %q: invalid expiration_after %q: %w", r.ID, r.ExpirationAfter, err)
			}
			rule.Action = &adminv1.LifecycleRule_Expiration{
				Expiration: &adminv1.LifecycleExpiration{After: durationpb.New(dur)},
			}
		case r.NoncurrentAfter != "":
			dur, err := time.ParseDuration(r.NoncurrentAfter)
			if err != nil {
				return nil, refused("rule %q: invalid noncurrent_after %q: %w", r.ID, r.NoncurrentAfter, err)
			}
			rule.Action = &adminv1.LifecycleRule_NoncurrentExpiration{
				NoncurrentExpiration: &adminv1.LifecycleNoncurrentExpiration{After: durationpb.New(dur), KeepNewest: r.KeepNewest},
			}
		default:
			return nil, refused("rule %q: expiration_after or noncurrent_after required", r.ID)
		}
		out = append(out, rule)
	}
	return out, nil
}
