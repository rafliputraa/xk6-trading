package trading

import (
	"context"
	"sync"
	"time"

	"google.golang.org/grpc/metadata"

	tradingpb "github.com/rafliputraa/xk6-trading/proto/generated"
)

// SessionManager implements the "single login per trader" pooling strategy. A
// VU logs in once, caches the session token, and refreshes it only when it is
// close to expiry. The token is attached to every outbound RPC as gRPC
// metadata, mirroring how a real trading client authenticates a long-lived
// session rather than re-authing on every order.
type SessionManager struct {
	mu           sync.RWMutex
	token        string
	expiresAt    time.Time
	traderID     string
	zone         string
	refreshAhead time.Duration // refresh this long before expiry
}

// NewSessionManager creates an empty session for a trader.
func NewSessionManager(traderID, zone string) *SessionManager {
	return &SessionManager{
		traderID:     traderID,
		zone:         zone,
		refreshAhead: 30 * time.Second,
	}
}

// loginFn is the RPC used to (re)authenticate. Injected so the session manager
// is testable without a live gRPC client.
type loginFn func(ctx context.Context, req *tradingpb.LoginRequest) (*tradingpb.LoginResponse, error)

// Ensure guarantees a valid, non-expiring-soon token, logging in if necessary.
// It is safe for concurrent use: the update path is serialised, the fast path
// (token still fresh) takes only a read lock.
func (s *SessionManager) Ensure(ctx context.Context, apiKey string, login loginFn) (string, error) {
	s.mu.RLock()
	if s.token != "" && time.Until(s.expiresAt) > s.refreshAhead {
		tok := s.token
		s.mu.RUnlock()
		return tok, nil
	}
	s.mu.RUnlock()

	s.mu.Lock()
	defer s.mu.Unlock()
	// Re-check under the write lock — another goroutine may have refreshed.
	if s.token != "" && time.Until(s.expiresAt) > s.refreshAhead {
		return s.token, nil
	}

	resp, err := login(ctx, &tradingpb.LoginRequest{
		TraderId: s.traderID,
		ApiKey:   apiKey,
		Zone:     s.zone,
	})
	if err != nil {
		return "", err
	}
	s.token = resp.GetSessionToken()
	s.expiresAt = time.Unix(0, resp.GetExpiresAtUnixNanos())
	return s.token, nil
}

// Token returns the current cached token without refreshing (may be empty).
func (s *SessionManager) Token() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.token
}

// authContext attaches the session token + correlation ids as gRPC metadata.
func (s *SessionManager) authContext(ctx context.Context, requestID string) context.Context {
	s.mu.RLock()
	tok := s.token
	s.mu.RUnlock()
	return metadata.AppendToOutgoingContext(ctx,
		"authorization", "Bearer "+tok,
		"x-trader-id", s.traderID,
		"x-request-id", requestID,
		"x-zone", s.zone,
	)
}
