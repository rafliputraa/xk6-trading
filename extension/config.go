package trading

import "time"

// Config is the JS-supplied client configuration. All fields are optional; zero
// values fall back to the defaults applied by (*Config).withDefaults so a JS
// caller can pass `{ orderAddr: "host:9090" }` and get sane production timeouts.
type Config struct {
	OrderAddr  string `js:"orderAddr"`  // host:port of the gRPC OrderService
	MarketAddr string `js:"marketAddr"` // host:port of the MarketDataService
	APIKey     string `js:"apiKey"`
	Zone       string `js:"zone"` // asia | europe | us (distributed sharding)
	Seed       int64  `js:"seed"` // deterministic stream offset per runner

	TLS                bool `js:"tls"`
	InsecureSkipVerify bool `js:"insecureSkipVerify"`

	// Timeouts / resilience (milliseconds on the JS side).
	DialTimeoutMs int `js:"dialTimeoutMs"`
	RPCTimeoutMs  int `js:"rpcTimeoutMs"`
	MaxRetries    int `js:"maxRetries"`
	BackoffBaseMs int `js:"backoffBaseMs"`
	BackoffMaxMs  int `js:"backoffMaxMs"`

	// EnableRESTFallback flips PlaceOrder to a REST path when the gRPC transport
	// is classified as unavailable (graceful degradation).
	EnableRESTFallback bool   `js:"enableRestFallback"`
	RESTBaseURL        string `js:"restBaseUrl"`
}

func (c Config) withDefaults() Config {
	if c.OrderAddr == "" {
		c.OrderAddr = "localhost:9090"
	}
	if c.MarketAddr == "" {
		c.MarketAddr = "localhost:9091"
	}
	if c.Zone == "" {
		c.Zone = "asia"
	}
	if c.DialTimeoutMs == 0 {
		c.DialTimeoutMs = 5000
	}
	if c.RPCTimeoutMs == 0 {
		c.RPCTimeoutMs = 2000
	}
	if c.MaxRetries == 0 {
		c.MaxRetries = 3
	}
	if c.BackoffBaseMs == 0 {
		c.BackoffBaseMs = 20
	}
	if c.BackoffMaxMs == 0 {
		c.BackoffMaxMs = 500
	}
	return c
}

func (c Config) dialTimeout() time.Duration  { return time.Duration(c.DialTimeoutMs) * time.Millisecond }
func (c Config) rpcTimeout() time.Duration   { return time.Duration(c.RPCTimeoutMs) * time.Millisecond }
func (c Config) backoffBase() time.Duration  { return time.Duration(c.BackoffBaseMs) * time.Millisecond }
func (c Config) backoffMax() time.Duration   { return time.Duration(c.BackoffMaxMs) * time.Millisecond }
