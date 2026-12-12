package extobjects

// ErrorClass is why bytes were refused, coarse enough to be a stable vector
// expectation. It is the one refusal vocabulary of every admission here.
type ErrorClass uint8

const (
	// ErrLength: the announced or actual size is outside the frame bounds.
	ErrLength ErrorClass = iota + 1
	// ErrUTF8: the body is not UTF-8.
	ErrUTF8
	// ErrSyntax: the text is not JSON (including a malformed numeric literal).
	ErrSyntax
	// ErrDuplicate: two object members have the same decoded name.
	ErrDuplicate
	// ErrShape: valid JSON of the wrong structure or numeric type.
	ErrShape
	// ErrValue: a well-formed value outside its grammar or range.
	ErrValue
	// ErrTrailing: bytes follow the JSON value.
	ErrTrailing
)

func (e ErrorClass) Error() string {
	switch e {
	case ErrLength:
		return "frame length is out of bounds"
	case ErrUTF8:
		return "frame is not UTF-8"
	case ErrSyntax:
		return "frame is not valid JSON"
	case ErrDuplicate:
		return "frame repeats an object member"
	case ErrShape:
		return "frame has the wrong structure"
	case ErrValue:
		return "frame has a value outside its grammar"
	case ErrTrailing:
		return "frame has trailing bytes"
	}
	return "frame refused"
}

// Name is the class's stable vector spelling.
func (e ErrorClass) Name() string {
	return [...]string{"", "length", "utf8", "syntax", "duplicate", "shape", "value", "trailing"}[e]
}

func require(condition bool) error {
	if condition {
		return nil
	}
	return ErrValue
}
