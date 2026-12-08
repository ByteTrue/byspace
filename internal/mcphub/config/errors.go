package config

import "errors"

// FailureKind says which step of reading or saving the config failed, so the settings page can
// explain it in its own words while the detail goes to the log.
type FailureKind string

const (
	// FailureUnreadable is a config file that exists but can't be read or parsed.
	FailureUnreadable FailureKind = "unreadable"
	// FailureRejected is a change the config refuses: an unknown vendor, a bad URL, a missing
	// default.
	FailureRejected FailureKind = "rejected"
	// FailureWrite is a valid change that couldn't be written to disk.
	FailureWrite FailureKind = "write"
)

// Failure is an error from Load or Update with its kind. Its message is the detail.
type Failure struct {
	Kind FailureKind
	Err  error
}

func (failure *Failure) Error() string { return failure.Err.Error() }

func (failure *Failure) Unwrap() error { return failure.Err }

// FailureKindOf returns the kind of a Load or Update error, or "" for any other error.
func FailureKindOf(err error) FailureKind {
	var failure *Failure
	if errors.As(err, &failure) {
		return failure.Kind
	}
	return ""
}

func failed(kind FailureKind, err error) error {
	if FailureKindOf(err) != "" {
		return err
	}
	return &Failure{Kind: kind, Err: err}
}
