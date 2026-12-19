package party

import "time"

// Clock supplies the time for every deadline in the package (invitation
// TTL, offline grace, idempotency and rate-bucket pruning). Tests inject a
// fake clock and advance it, so no test ever sleeps for60 or300 seconds.
type Clock interface {
	Now() time.Time
}

// RealClock is the production clock.
type RealClock struct{}

// Now returns the wall clock.
func (RealClock) Now() time.Time { return time.Now() }
