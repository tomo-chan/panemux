package relay

import "time"

// Clock is the relay's replaceable time source. Production uses the system
// clock; tests advance a fake clock to exercise retry and notification timing.
type Clock interface {
	Now() time.Time
	After(time.Duration) <-chan time.Time
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time {
	return time.After(d)
}

// RealClock is the production Clock implementation.
var RealClock Clock = realClock{}
