package core

import (
	"errors"
	"fmt"
	"syscall"
	"time"
)

// Class says who has to act on an error. The HTTP status and the CLI exit code follow from it.
type Class int

const (
	ClassJig          Class = iota // the jig could not act
	ClassInternal                  // a bug in the jig
	ClassUnauthorized              // no valid token
	ClassInput                     // the request is wrong
	ClassNotFound                  // the thing named does not exist
	ClassTooLarge                  // the request body is over the limit
	ClassConflict                  // refused: hold, mode or chip
)

// Error is a jig error: why the jig could not do what was asked. It never describes the firmware.
type Error struct {
	Code      string         `json:"code"`
	Reason    string         `json:"reason"`
	Retryable bool           `json:"retryable"`
	Details   map[string]any `json:"details,omitempty"`
	Class     Class          `json:"-"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Reason }

// With adds a detail that a program can read without parsing the reason.
func (e *Error) With(key string, value any) *Error {
	c := *e
	c.Details = map[string]any{key: value}
	for k, v := range e.Details {
		c.Details[k] = v
	}
	return &c
}

// Fail is a jig error the caller may retry once the cause is gone.
func Fail(code, format string, args ...any) *Error {
	return &Error{Code: code, Reason: fmt.Sprintf(format, args...), Retryable: true}
}

// Broken is a jig error that repeating the request will not fix.
func Broken(code, format string, args ...any) *Error {
	return &Error{Code: code, Reason: fmt.Sprintf(format, args...)}
}

// Refuse is a conflict with the hold, a mode or the connected chip.
func Refuse(code string, retryable bool, format string, args ...any) *Error {
	return &Error{Code: code, Reason: fmt.Sprintf(format, args...), Retryable: retryable, Class: ClassConflict}
}

// BadInput says what is wrong with the request.
func BadInput(format string, args ...any) *Error {
	return &Error{Code: "invalid_input", Reason: fmt.Sprintf(format, args...), Class: ClassInput}
}

// NotFound says that the thing the request names does not exist.
func NotFound(code, format string, args ...any) *Error {
	return &Error{Code: code, Reason: fmt.Sprintf(format, args...), Class: ClassNotFound}
}

// Unauthorized is the one answer to every request without a valid token.
var Unauthorized = &Error{Code: "unauthorized", Reason: "A valid token is required.", Class: ClassUnauthorized}

// TokensUnreadable is the answer to a request with a token while the jig cannot check any. Why it cannot is only in the
// service log, because whoever asks is not known.
var TokensUnreadable = Fail("tokens_unreadable", "The jig cannot read its list of tokens; its service log says why.")

// asError turns any error into a jig error.
func asError(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		return Fail("disk_full", "The jig's disk is full: %v", err)
	}
	return &Error{Code: "internal", Reason: err.Error(), Class: ClassInternal}
}

// Time is a moment with 1 ms resolution, always in UTC.
type Time struct{ time.Time }

const timeFormat = "2006-01-02T15:04:05.000Z07:00"

func (t Time) MarshalJSON() ([]byte, error) {
	return []byte(`"` + t.UTC().Format(timeFormat) + `"`), nil
}

func (t *Time) UnmarshalJSON(b []byte) error {
	return t.Time.UnmarshalJSON(b)
}

func (t Time) String() string { return t.UTC().Format(timeFormat) }

// Result is every response of the jig: an observation or a jig error, never a mix.
type Result struct {
	OK       bool   `json:"ok"`
	Observed any    `json:"observed,omitempty"`
	Error    *Error `json:"error,omitempty"`
	At       *Time  `json:"at,omitempty"`
	Run      string `json:"run,omitempty"`
	// Warnings are about the request, such as a secret that is too short to be hidden everywhere.
	Warnings []string `json:"warnings,omitempty"`
}

// Failed is the result for an error raised outside an operation.
func Failed(err error) Result { return Result{Error: asError(err)} }
