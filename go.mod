// Module for the xk6-trading extension and the mock trading backend.
//
// The extension is compiled INTO a custom k6 binary via xk6 (see Makefile
// target `build-k6`). The mock server is a standalone binary (`make mock`).
//
// NOTE: go.sum is intentionally not committed. Run `go mod tidy` (or let the
// `xk6 build` step resolve it) to materialise the dependency graph. Versions
// below are pinned to the k6 v0.51.x line, which is the last release verified
// against this extension's module API.
module github.com/rafliputraa/xk6-trading

go 1.21

require (
	github.com/google/uuid v1.6.0
	github.com/rs/zerolog v1.33.0
	go.k6.io/k6 v0.51.0
	google.golang.org/grpc v1.64.0
	google.golang.org/protobuf v1.34.2
)
