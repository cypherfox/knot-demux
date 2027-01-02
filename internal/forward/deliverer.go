package forward

import (
	"context"

	"github.com/google/uuid"
)

// deliverer delivers events to one target. Each type of sink has its own.
type deliverer interface {
	// run works until ctx ends, or until everything is delivered after drain.
	run(ctx context.Context)
	// deliver accepts an event without waiting. It may drop the event, as
	// delivery is at most once, and then reports it.
	deliver(d delivery)
	// drain makes run return once it has delivered what it holds.
	drain()
	// connected is nil as long as that is not known.
	connected() *bool
}

type delivery struct {
	event []byte
	sinks []uuid.UUID // because of which it is delivered
}

// observer learns what happens to a target. Problems are shown to users, so
// they must not reveal anything about demux's own network.
type observer struct {
	state     func(connected bool, problem string)
	delivered func(sinks []uuid.UUID)
	dropped   func(reason string, events int)
}

var deliverers = map[string]func(*Forwarder, Target, observer) deliverer{
	"knot-websocket": newSocket,
}
