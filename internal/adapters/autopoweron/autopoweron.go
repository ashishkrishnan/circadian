// Package autopoweron is the wake method for nodes whose firmware powers
// them on when mains returns: there is nothing to do but wait.
package autopoweron

import (
	"context"

	"circadian/internal/adapter"
)

// Name is the adapter name used in the model.
const Name = "autopoweron"

// Adapter implements adapter.Waker.
type Adapter struct{}

// Wake does nothing; the sequencer then waits for the node to come up.
func (Adapter) Wake(context.Context, adapter.Request) error { return nil }
