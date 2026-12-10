// Package apierr carries protocol error codes from services to the HTTP and WebSocket layers.
package apierr

import (
	"errors"
	"fmt"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
)

// Error is an error whose code and message are safe to show to the client.
type Error struct {
	Code    litecomv1.ErrorCode
	Message string
}

func (e *Error) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }

func New(code litecomv1.ErrorCode, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

func Invalid(format string, args ...any) *Error {
	return New(litecomv1.ErrorCode_ERROR_CODE_INVALID, format, args...)
}

var (
	Unauthenticated = New(litecomv1.ErrorCode_ERROR_CODE_UNAUTHENTICATED, "not signed in or session expired")
	Forbidden       = New(litecomv1.ErrorCode_ERROR_CODE_FORBIDDEN, "not allowed")
	RateLimited     = New(litecomv1.ErrorCode_ERROR_CODE_RATE_LIMITED, "too many attempts; try again shortly")
)

// As returns err as an *Error, or nil when it is not one (an internal failure).
func As(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return nil
}
