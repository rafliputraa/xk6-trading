// Package trading is the k6 extension registered as `k6/x/trading`. It provides
// a high-performance gRPC trading client (order placement + lifecycle + market
// data streaming) with built-in session pooling, correlation tracking and a
// rich custom-metric suite, all driven from k6 JS scenario scripts.
//
// Build it into a custom k6 binary:
//
//	xk6 build --with github.com/rafliputraa/xk6-trading=.
//
// Then in JS:
//
//	import trading from 'k6/x/trading';
//	const client = trading.newClient({ orderAddr: __ENV.ORDER_ADDR, zone: 'asia' });
package trading

import (
	"errors"
	"os"
	"sync"

	"github.com/rs/zerolog"
	"go.k6.io/k6/js/common"
	"go.k6.io/k6/js/modules"

	"github.com/rafliputraa/xk6-trading/extension/data"
	xmetrics "github.com/rafliputraa/xk6-trading/extension/metrics"
)

// RootModule is the process-wide singleton. It owns the custom metric set,
// which is registered exactly once against k6's shared metric registry.
type RootModule struct {
	once    sync.Once
	metrics *xmetrics.Metrics
}

// ModuleInstance is created per VU and per import; it is the JS-facing surface.
type ModuleInstance struct {
	vu   modules.VU
	root *RootModule
}

// Interface compliance.
var (
	_ modules.Module   = &RootModule{}
	_ modules.Instance = &ModuleInstance{}
)

func init() {
	modules.Register("k6/x/trading", New())
}

// New returns the root module. k6 calls it once at startup.
func New() *RootModule { return &RootModule{} }

// NewModuleInstance is called by k6 for every VU. Custom metrics must be
// registered against the registry exposed via InitEnv (non-nil only during the
// init phase), so we guard registration with a sync.Once.
func (r *RootModule) NewModuleInstance(vu modules.VU) modules.Instance {
	if env := vu.InitEnv(); env != nil {
		r.once.Do(func() {
			r.metrics = xmetrics.Register(env.Registry)
		})
	}
	return &ModuleInstance{vu: vu, root: r}
}

// Exports declares the JS-visible surface of `k6/x/trading`.
func (mi *ModuleInstance) Exports() modules.Exports {
	return modules.Exports{
		Named: map[string]interface{}{
			"newClient":   mi.newClient,
			"symbolCount": data.SymbolCount,
		},
	}
}

// newClient constructs a per-VU trading client from a JS config object.
func (mi *ModuleInstance) newClient(cfg Config) *Client {
	rt := mi.vu.Runtime()
	if mi.root.metrics == nil {
		common.Throw(rt, errors.New(
			"k6/x/trading: metrics not initialised — call newClient from init context "+
				"(module scope) so custom metrics register before the run"))
	}
	logger := zerolog.New(os.Stderr).
		With().Timestamp().Str("component", "xk6-trading").Logger().
		Level(zerolog.WarnLevel)

	return &Client{
		vu:     mi.vu,
		cfg:    cfg.withDefaults(),
		m:      mi.root.metrics,
		logger: logger,
	}
}
