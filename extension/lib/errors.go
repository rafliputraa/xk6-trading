package lib

import (
	"context"
	"errors"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ErrorClass buckets every failure mode into a small, dashboard-friendly set.
// The Grafana "error rate breakdown by category" panel groups on this string,
// so keep the cardinality low and the values stable.
type ErrorClass string

const (
	ClassNone       ErrorClass = "none"
	ClassNetwork    ErrorClass = "network"     // timeout, conn refused, DNS
	ClassValidation ErrorClass = "validation"  // bad symbol/qty/price
	ClassBusiness   ErrorClass = "business"    // margin, risk-engine reject
	ClassRateLimit  ErrorClass = "rate_limit"  // server backpressure
	ClassGRPC       ErrorClass = "grpc"        // other transport-level gRPC errors
	ClassUnknown    ErrorClass = "unknown"
)

// Retriable reports whether a failure of this class is worth retrying with
// backoff. Validation/business rejects are deterministic — retrying just wastes
// capacity and skews the acceptance-rate metric.
func (c ErrorClass) Retriable() bool {
	switch c {
	case ClassNetwork, ClassRateLimit:
		return true
	default:
		return false
	}
}

// Classify maps an arbitrary error (usually a gRPC status) onto an ErrorClass.
// Ordering matters: context deadlines are network-ish, resource-exhausted is
// rate limiting, and the invalid/failed-precondition family splits into
// validation vs. business by inspecting the message.
func Classify(err error) ErrorClass {
	if err == nil {
		return ClassNone
	}

	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return ClassNetwork
	}

	st, ok := status.FromError(err)
	if !ok {
		// Non-gRPC error — fall back to string sniffing for common net failures.
		return classifyByMessage(err.Error())
	}

	switch st.Code() {
	case codes.OK:
		return ClassNone
	case codes.DeadlineExceeded, codes.Unavailable, codes.Aborted:
		return ClassNetwork
	case codes.ResourceExhausted:
		return ClassRateLimit
	case codes.InvalidArgument, codes.OutOfRange, codes.NotFound:
		return ClassValidation
	case codes.FailedPrecondition, codes.PermissionDenied:
		// Insufficient margin / risk reject arrive as FailedPrecondition.
		return ClassBusiness
	default:
		return ClassGRPC
	}
}

func classifyByMessage(msg string) ErrorClass {
	m := strings.ToLower(msg)
	switch {
	case strings.Contains(m, "timeout"), strings.Contains(m, "deadline"),
		strings.Contains(m, "connection refused"), strings.Contains(m, "no such host"),
		strings.Contains(m, "eof"), strings.Contains(m, "reset by peer"):
		return ClassNetwork
	case strings.Contains(m, "rate"), strings.Contains(m, "exhausted"):
		return ClassRateLimit
	case strings.Contains(m, "invalid"), strings.Contains(m, "out of range"):
		return ClassValidation
	case strings.Contains(m, "margin"), strings.Contains(m, "risk"), strings.Contains(m, "rejected"):
		return ClassBusiness
	default:
		return ClassUnknown
	}
}
