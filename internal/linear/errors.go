package linear

import (
	"errors"
	"net/url"
)

// What went wrong, for errors.Is. Every error the Client returns is an
// *Error whose Kind is one of these.
var (
	// Linear answered with GraphQL errors, or refused a change.
	ErrAPI = errors.New("linear: API error")
	// The issue, view, project or team doesn't exist, or you can't see it.
	ErrNotFound = errors.New("linear: not found")
	// The response wasn't what a GraphQL answer looks like.
	ErrBadResponse = errors.New("linear: bad response")
	// The request didn't get an answer (network trouble, a timeout).
	ErrRequestFailed = errors.New("linear: request failed")
	// Linear answered with a status other than 200.
	ErrHTTPStatus = errors.New("linear: HTTP status")
	// A download was bigger than its limit.
	ErrTooLarge = errors.New("linear: too large")
)

// Error is a failed call. Error() is the message to show the user:
// Linear's own wording when it gave one, else ours.
type Error struct {
	Kind    error
	Message string
	// The underlying failure, when there is one (a network error).
	Err error
}

func (e *Error) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return e.Kind.Error()
}

func (e *Error) Unwrap() []error {
	if e.Err != nil {
		return []error{e.Kind, e.Err}
	}
	return []error{e.Kind}
}

func apiError(msg string) *Error { return &Error{Kind: ErrAPI, Message: msg} }

func badResponse(msg string) *Error { return &Error{Kind: ErrBadResponse, Message: msg} }

func notFound() *Error {
	return &Error{Kind: ErrNotFound, Message: "not found (check the id, or whether you can access it)"}
}

func refused() *Error { return apiError("Linear didn't accept it") }

// networkError words a transport failure without the `Post "<url>":` that
// net/http puts in front.
func networkError(err error) *Error {
	inner := err
	var ue *url.Error
	if errors.As(err, &ue) {
		inner = ue.Err
	}
	return &Error{Kind: ErrRequestFailed, Message: "network error: " + inner.Error(), Err: err}
}
