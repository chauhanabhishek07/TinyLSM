package engine

// UpdateMode controls what SetEx does depending on whether the key
// already exists.
type UpdateMode int

const (
	ModeUpsert UpdateMode = 0 // add the key, or overwrite it if it exists
	ModeInsert UpdateMode = 1 // add the key only if it does not exist yet
	ModeUpdate UpdateMode = 2 // overwrite the key only if it already exists
)

// allowsWrite reports whether this mode permits a write, given whether
// the key currently exists.
func (mode UpdateMode) allowsWrite(keyExists bool) bool {
	switch mode {
	case ModeUpsert:
		return true
	case ModeInsert:
		return !keyExists
	case ModeUpdate:
		return keyExists
	default:
		panic("unknown update mode")
	}
}
