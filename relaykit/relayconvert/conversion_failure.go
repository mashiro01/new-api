package relayconvert

import (
	"fmt"

	"github.com/QuantumNous/new-api/relaykit/types"
)

type ConversionFailureScope string

const (
	ConversionFailureScopeRequest  ConversionFailureScope = "request"
	ConversionFailureScopeRoute    ConversionFailureScope = "route"
	ConversionFailureScopeInternal ConversionFailureScope = "internal"
)

// ConversionFailure preserves path-only provenance for a failed conversion.
// It never contains request bodies or field values.
type ConversionFailure struct {
	Scope             ConversionFailureScope
	From              types.RelayFormat
	To                types.RelayFormat
	ConverterID       string
	StepIndex         int
	Completed         []RequestStep
	DispositionStages []RequestFieldDisposition
	FinalDispositions []RequestFieldDisposition
	Err               error
}

func (e *ConversionFailure) Error() string {
	if e == nil {
		return "request conversion failed"
	}
	if e.ConverterID == "" {
		return fmt.Sprintf("request conversion from %s to %s failed: %v", e.From, e.To, e.Err)
	}
	return fmt.Sprintf("request conversion %s failed at step %d: %v", e.ConverterID, e.StepIndex, e.Err)
}

func (e *ConversionFailure) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}
