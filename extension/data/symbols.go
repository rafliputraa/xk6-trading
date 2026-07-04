// Package data generates realistic trading traffic: instrument selection,
// price/quantity distributions and fully-formed order requests. It is
// deterministic per seed so multi-region runners can reproduce the same stream.
package data

// Instrument carries the reference (mid) price used to derive realistic limit
// prices and stop triggers. Prices are in the instrument's quote currency
// minor unit convention used by the mock server (IDR for LQ45, USDT for crypto).
type Instrument struct {
	Symbol   string
	RefPrice float64
	// TickSize is the minimum price increment; generated prices snap to it.
	TickSize float64
	// LotSize is the minimum tradable quantity increment.
	LotSize float64
}

// Universe is a 50+ instrument mix: Indonesian LQ45/IDX30 blue chips plus
// liquid crypto pairs. Reference prices are representative, not live — the
// point is realistic *shape*, not a market snapshot.
var Universe = []Instrument{
	// --- LQ45 / IDX30 large caps (IDR) ---
	{"BBCA", 9800, 25, 100},
	{"BBRI", 4500, 5, 100},
	{"BMRI", 6200, 25, 100},
	{"BBNI", 5400, 25, 100},
	{"TLKM", 3100, 5, 100},
	{"ASII", 4700, 25, 100},
	{"UNVR", 2500, 5, 100},
	{"ICBP", 11200, 25, 100},
	{"INDF", 6600, 25, 100},
	{"GGRM", 21000, 25, 100},
	{"HMSP", 850, 1, 100},
	{"KLBF", 1600, 1, 100},
	{"ANTM", 1550, 1, 100},
	{"PGAS", 1400, 1, 100},
	{"PTBA", 2700, 5, 100},
	{"ADRO", 2600, 5, 100},
	{"INCO", 4100, 5, 100},
	{"SMGR", 4300, 5, 100},
	{"INTP", 8200, 25, 100},
	{"CPIN", 5100, 25, 100},
	{"UNTR", 24500, 25, 100},
	{"MDKA", 2400, 5, 100},
	{"AMRT", 2900, 5, 100},
	{"MEDC", 1300, 1, 100},
	{"ITMG", 25500, 25, 100},
	{"TOWR", 900, 1, 100},
	{"EXCL", 2300, 5, 100},
	{"BRPT", 950, 1, 100},
	{"TPIA", 7600, 25, 100},
	{"ARTO", 2800, 5, 100},
	{"GOTO", 55, 1, 100},
	{"BUKA", 130, 1, 100},
	{"EMTK", 470, 1, 100},
	{"BRIS", 2600, 5, 100},
	{"BFIN", 1100, 1, 100},

	// --- Liquid crypto pairs (USDT) ---
	{"BTCUSDT", 68000, 0.1, 0.0001},
	{"ETHUSDT", 3600, 0.01, 0.001},
	{"BNBUSDT", 590, 0.1, 0.001},
	{"SOLUSDT", 165, 0.01, 0.01},
	{"XRPUSDT", 0.52, 0.0001, 1},
	{"ADAUSDT", 0.45, 0.0001, 1},
	{"DOGEUSDT", 0.16, 0.00001, 10},
	{"AVAXUSDT", 36, 0.01, 0.1},
	{"DOTUSDT", 7.2, 0.001, 0.1},
	{"MATICUSDT", 0.72, 0.0001, 1},
	{"LINKUSDT", 18, 0.01, 0.1},
	{"TRXUSDT", 0.12, 0.00001, 10},
	{"LTCUSDT", 84, 0.01, 0.01},
	{"ATOMUSDT", 9.1, 0.001, 0.1},
	{"NEARUSDT", 6.4, 0.001, 0.1},
	{"ARBUSDT", 1.1, 0.0001, 1},
}

// SymbolCount is exported so tests and docs can assert the "50+" requirement.
var SymbolCount = len(Universe)
