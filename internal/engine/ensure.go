package engine

import "fmt"

// ensure panics if condition is false. It guards against programmer
// mistakes (for example, a row that does not match its schema). Bad data
// read from disk is reported with returned errors instead.
func ensure(condition bool, format string, args ...any) {
	if !condition {
		panic(fmt.Sprintf(format, args...))
	}
}
