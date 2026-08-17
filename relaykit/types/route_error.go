package types

import "fmt"

// RouteIneligibleError reports that a valid source request cannot be
// represented by one candidate route. It is safe to continue with another
// candidate and must not be treated as a channel health failure.
type RouteIneligibleError struct {
	Reason string
}

func (e *RouteIneligibleError) Error() string {
	if e == nil || e.Reason == "" {
		return "request is not representable by this route"
	}
	return fmt.Sprintf("request is not representable by this route: %s", e.Reason)
}
