package jamf

import (
	"errors"
	"fmt"
)

type httpError int

func (e httpError) Error() string {
	return fmt.Sprintf("Jamf API returned HTTP %d", int(e))
}

// StatusCode extracts an HTTP status from a Jamf API error.
func StatusCode(err error) (int, bool) {
	code, ok := errors.AsType[httpError](err)
	return int(code), ok
}
