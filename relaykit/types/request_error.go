package types

import "fmt"

type RequestInvalidError struct {
	Err error
}

func NewRequestInvalidError(format string, args ...any) *RequestInvalidError {
	return &RequestInvalidError{Err: fmt.Errorf(format, args...)}
}

func (e *RequestInvalidError) Error() string {
	if e == nil || e.Err == nil {
		return "invalid request"
	}
	return e.Err.Error()
}

func (e *RequestInvalidError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}
