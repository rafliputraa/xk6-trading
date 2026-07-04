package lib

import (
	"sync"
)

// Correlation ties a client-side RequestId/IdempotencyKey to the OrderId the
// server eventually assigns. A load VU places an order, then later cancels or
// replaces it — this tracker lets those follow-up RPCs resolve the OrderId and
// lets async StreamOrderUpdates events be matched back to the placing request.
//
// One tracker instance is held per VU, so contention is low, but we still guard
// with an RWMutex because the order-update stream is consumed on a separate
// goroutine from the main VU iteration loop.
type Correlation struct {
	mu sync.RWMutex
	// requestID -> orderID
	byRequest map[string]string
	// orderID -> record (for lifecycle bookkeeping)
	byOrder map[string]*OrderRecord
}

// OrderRecord captures the timeline of a single order for latency accounting.
type OrderRecord struct {
	RequestID       string
	IdempotencyKey  string
	OrderID         string
	Symbol          string
	CreatedNanos    int64 // client send time
	AcceptedNanos   int64 // first ACCEPTED observation (0 until seen)
	TerminalNanos   int64 // FILLED/CANCELED/REJECTED time (0 until seen)
	LastStatus      int32 // tradingpb.OrderStatus as int
}

// NewCorrelation builds an empty per-VU tracker.
func NewCorrelation() *Correlation {
	return &Correlation{
		byRequest: make(map[string]string, 1024),
		byOrder:   make(map[string]*OrderRecord, 1024),
	}
}

// Track registers a freshly placed order.
func (c *Correlation) Track(rec *OrderRecord) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if rec.RequestID != "" {
		c.byRequest[rec.RequestID] = rec.OrderID
	}
	c.byOrder[rec.OrderID] = rec
}

// Get returns the record for an order id, if known.
func (c *Correlation) Get(orderID string) (*OrderRecord, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	rec, ok := c.byOrder[orderID]
	return rec, ok
}

// MarkAccepted records the first ACCEPTED transition and returns the create→
// accept latency in nanoseconds (0 if the order is unknown or already marked).
func (c *Correlation) MarkAccepted(orderID string, atNanos int64) int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	rec, ok := c.byOrder[orderID]
	if !ok || rec.AcceptedNanos != 0 {
		return 0
	}
	rec.AcceptedNanos = atNanos
	return atNanos - rec.CreatedNanos
}

// MarkTerminal records a terminal transition (FILLED/CANCELED/REJECTED).
func (c *Correlation) MarkTerminal(orderID string, status int32, atNanos int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if rec, ok := c.byOrder[orderID]; ok {
		rec.TerminalNanos = atNanos
		rec.LastStatus = status
	}
}

// Len reports how many orders this VU is currently tracking (used to expose a
// rough per-VU working-set gauge).
func (c *Correlation) Len() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.byOrder)
}
