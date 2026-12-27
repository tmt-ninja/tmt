package colabschema

// The native own records are typed with serde derives over a JSON value. A
// derived struct reads an object (unknown members refused) or, positionally,
// an array; a missing or null Option member is None, a missing required one
// is an error. record reproduces exactly that and nothing more.

type fieldKind uint8

const (
	required  fieldKind = iota // a non-Option member, possibly typed JSON (`Value`)
	option                     // Option<T>: missing or null is None
	defaulted                  // #[serde(default)] Option<T>: may also end an array early
)

type field struct {
	name string
	kind fieldKind
}

// record returns the struct's members by name; a None member is absent.
func record(value any, fields []field) (map[string]any, bool) {
	out := make(map[string]any, len(fields))
	switch value := value.(type) {
	case map[string]any:
		for name := range value {
			if !knownField(fields, name) {
				return nil, false
			}
		}
		for _, f := range fields {
			member, found := value[f.name]
			switch {
			case found && (f.kind == required || member != nil):
				out[f.name] = member
			case !found && f.kind == required:
				return nil, false
			}
		}
	case []any:
		if len(value) > len(fields) {
			return nil, false
		}
		for i, f := range fields {
			if i >= len(value) {
				if f.kind != defaulted {
					return nil, false
				}
				continue
			}
			if value[i] != nil || f.kind == required {
				out[f.name] = value[i]
			}
		}
	default:
		return nil, false
	}
	return out, true
}

func knownField(fields []field, name string) bool {
	for _, f := range fields {
		if f.name == name {
			return true
		}
	}
	return false
}

func fieldsOf(kind fieldKind, names ...string) []field {
	out := make([]field, len(names))
	for i, name := range names {
		out[i] = field{name, kind}
	}
	return out
}

// texts reads required string members; a missing Option member reads "".
func texts(m map[string]any, names ...string) ([]string, bool) {
	out := make([]string, len(names))
	for i, name := range names {
		value, found := m[name]
		if !found {
			continue
		}
		text, ok := value.(string)
		if !ok {
			return nil, false
		}
		out[i] = text
	}
	return out, true
}

// u8Field is serde's u8: an integer literal from 0 to 255.
func u8Field(value any) (uint8, bool) {
	n, ok := jsonUint(value)
	return uint8(n), ok && n <= 255
}
