package policy

import (
	"context"
	"errors"
	"fmt"
)

type Error struct {
	Code  string
	Cause error
}

func (e *Error) Error() string { return e.Cause.Error() }
func (e *Error) Unwrap() error { return e.Cause }

func Fail(code, message string, args ...any) error {
	return &Error{code, fmt.Errorf(message, args...)}
}

func Wrap(code string, cause error) error { return &Error{code, cause} }

func Code(err error) string {
	if err == nil {
		return ""
	}
	var coded *Error
	if errors.As(err, &coded) {
		return coded.Code
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled"
	}
	return "operation_failed"
}
