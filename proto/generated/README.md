# `proto/generated` — build-time output

This directory holds the `protoc`-generated Go bindings (`*.pb.go`,
`*_grpc.pb.go`) for the contracts in `../order_types.proto` and
`../order_service.proto`. The generated files are intentionally **not**
committed (see the repo `.gitignore`) — they are produced deterministically
from the `.proto` sources.

Generate them once before building anything Go:

```bash
make tools   # installs protoc-gen-go / protoc-gen-go-grpc (needs protoc on PATH)
make proto   # writes tradingpb into this directory
```

The generated package name is `tradingpb`
(`option go_package = "...;tradingpb"`). Both the xk6 extension and the mock
server import it as:

```go
import tradingpb "github.com/rafliputraa/xk6-trading/proto/generated"
```
