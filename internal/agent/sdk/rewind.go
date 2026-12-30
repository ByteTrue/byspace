package sdk

// RewindRefused means the provider knows it left both the conversation and
// files untouched. An interrupted transport cannot establish that guarantee.
type RewindRefused struct{ Err error }

func (e RewindRefused) Error() string { return e.Err.Error() }
func (e RewindRefused) Unwrap() error { return e.Err }
