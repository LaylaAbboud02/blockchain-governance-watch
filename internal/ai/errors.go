package ai

import (
	"errors"
	"fmt"
	"time"
)

// Class says how the job layer must react to a failed call (D-91).
type Class string

const (
	// ClassRetryable: transient (timeouts, 5xx, overloaded upstream).
	ClassRetryable Class = "retryable"
	// ClassRateLimited: 429; retry after RetryAfter when set.
	ClassRateLimited Class = "rate_limited"
	// ClassAuth: invalid or missing credentials. Never retried.
	ClassAuth Class = "auth"
	// ClassCredits: the provider account has no credits left. Never retried.
	ClassCredits Class = "credits"
	// ClassBudget: the application budget would be exceeded. Never retried.
	ClassBudget Class = "budget"
	// ClassInvalid: the request is invalid, too large or unsupported
	// (including no endpoint satisfying the routing policy). Never retried.
	ClassInvalid Class = "invalid"
	// ClassPolicy: the response violates the routing policy (an unexpected
	// provider or model served it). Never retried; investigate.
	ClassPolicy Class = "policy"
	// ClassBadResponse: the response is malformed (wrong dimensions,
	// non-finite values, unparsable body). Retried a bounded number of times.
	ClassBadResponse Class = "bad_response"
)

// Error is a classified provider error.
type Error struct {
	Class      Class
	Status     int           // HTTP status, 0 if none
	RetryAfter time.Duration // from Retry-After, 0 if none
	Message    string
	Err        error
}

func (e *Error) Error() string {
	s := fmt.Sprintf("ai %s error", e.Class)
	if e.Status != 0 {
		s += fmt.Sprintf(" (HTTP %d)", e.Status)
	}
	if e.Message != "" {
		s += ": " + e.Message
	}
	if e.Err != nil {
		s += ": " + e.Err.Error()
	}
	return s
}

func (e *Error) Unwrap() error { return e.Err }

// Retryable reports whether the job layer may retry the call.
func (c Class) Retryable() bool {
	return c == ClassRetryable || c == ClassRateLimited || c == ClassBadResponse
}

// ClassOf returns the class of err: its *Error class, ClassRetryable for an
// unclassified error. Callers check context cancellation first.
func ClassOf(err error) Class {
	var e *Error
	if errors.As(err, &e) {
		return e.Class
	}
	return ClassRetryable
}

// RetryAfterOf returns the provider's Retry-After, if any.
func RetryAfterOf(err error) time.Duration {
	var e *Error
	if errors.As(err, &e) {
		return e.RetryAfter
	}
	return 0
}
