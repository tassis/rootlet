package server

// Problem is a transport-independent, explicitly public failure. Cause is kept
// for classification/logging, never serialized or forwarded as an HTTP detail.
type Problem struct {
	Category ProblemCategory
	Code     string
	Message  string
	Cause    error
}

type ProblemCategory string

const (
	ProblemInvalid     ProblemCategory = "invalid"
	ProblemConflict    ProblemCategory = "conflict"
	ProblemUnavailable ProblemCategory = "unavailable"
	ProblemIntegrity   ProblemCategory = "integrity"
	ProblemInternal    ProblemCategory = "internal"
)

func (p *Problem) Error() string {
	if p.Cause != nil {
		return p.Message + ": " + p.Cause.Error()
	}
	return p.Message
}
func (p *Problem) Unwrap() error { return p.Cause }
