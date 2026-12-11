package delivery

import "errors"

// Delivery stages, as native host/delivery.rs DeliveryStage::as_str names
// them. Only a failure in StagePrepare sent nothing (DeliveryError::uncertain
// is stage != Prepare).
const (
	StagePrepare = "prepare"
	StagePaste   = "paste"
	StageLiteral = "literal"
	StageSubmit  = "submit"
)

// StageError records the input stage, its failure and any subsequent cleanup
// error. Classification by the original cause uses Err.
type StageError struct {
	Stage   string
	Err     error
	Cleanup error
}

func (e *StageError) Error() string { return e.Unwrap().Error() }

func (e *StageError) Unwrap() error {
	if e.Cleanup == nil {
		return e.Err
	}
	return errors.Join(e.Err, e.Cleanup)
}

// AtStage wraps err with the stage it failed in; nil stays nil.
func AtStage(stage string, err error) error {
	if err == nil {
		return nil
	}
	return &StageError{Stage: stage, Err: err}
}

// FailedStage is the stage a pane-input error records, or StagePrepare when
// none was recorded.
func FailedStage(err error) string {
	var staged *StageError
	if errors.As(err, &staged) {
		return staged.Stage
	}
	return StagePrepare
}
