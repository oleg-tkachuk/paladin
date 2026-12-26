module github.com/oleg-tkachuk/paladin/sdk/go

go 1.27.0

toolchain go1.27.5

require (
	buf.build/gen/go/bufbuild/protovalidate/protocolbuffers/go v1.36.12-20261204210525-474a40234d2e.2
	buf.build/go/protovalidate v1.4.1
	connectrpc.com/connect/v2 v2.2.0
	github.com/oleg-tkachuk/limes v1.0.0-rc.84
	github.com/oleg-tkachuk/limes/biscuit v0.2.4
	github.com/spiffe/go-spiffe/v2 v2.11.0
	google.golang.org/genproto v0.0.0-20261221170044-6871568f69e5
	google.golang.org/genproto/googleapis/api v0.0.0-20261221170044-6871568f69e5
	google.golang.org/genproto/googleapis/rpc v0.0.0-20261221170044-6871568f69e5
	google.golang.org/protobuf v1.36.12
)

require (
	cel.dev/cel-go v0.33.5 // indirect
	cel.dev/expr v0.27.0 // indirect
	github.com/antlr4-go/antlr/v4 v4.13.1 // indirect
	github.com/coder/websocket v1.8.17 // indirect
	github.com/eclipse-biscuit/biscuit-go/v2 v2.2.3 // indirect
	go.yaml.in/yaml/v3 v3.0.6 // indirect
	golang.org/x/exp v0.0.0-20261221221335-b60be12c2001 // indirect
	golang.org/x/text v0.45.0 // indirect
)
