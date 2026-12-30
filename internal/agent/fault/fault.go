// Package fault has the errors whose text is fit for users. The agent answers a request
// with the text of such an error. Of every other error, users learn only that there was
// one, and the log has the details.
package fault

import (
	"errors"
	"fmt"

	"connectrpc.com/connect"
)

// Error is why something cannot be done, in words for the user.
type Error struct {
	// Code tells a program what kind of problem it is.
	Code connect.Code

	text  string
	cause error
}

func (e *Error) Error() string { return e.text }

// Unwrap returns the error behind it, if there is one.
func (e *Error) Unwrap() error { return e.cause }

// Of returns an error with a code.
func Of(code connect.Code, text string) error { return &Error{Code: code, text: text} }

// New returns an error for a wish that does not fit the state of things.
func New(text string) error { return Of(connect.CodeFailedPrecondition, text) }

// Newf is like New with a format. An error that the format includes has to be fit for
// users too.
func Newf(format string, args ...any) error {
	err := fmt.Errorf(format, args...)
	return &Error{Code: connect.CodeFailedPrecondition, text: err.Error(), cause: errors.Unwrap(err)}
}

// Missing returns an error for something that does not exist, or not any more.
func Missing(format string, args ...any) error {
	return Of(connect.CodeNotFound, fmt.Sprintf(format, args...))
}
