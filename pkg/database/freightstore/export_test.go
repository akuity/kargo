package freightstore

import "context"

// NewTestWaitingStore exposes a waitingStore to the external freightstore_test
// package. Tests using testutil must live there, because testutil imports
// freightstore and an in-package test importing it would be an import cycle.
func NewTestWaitingStore(
	backingStore Store,
	readyFun func(context.Context) (bool, error),
) Store {
	return &waitingStore{
		backingStore: backingStore,
		readyFun:     readyFun,
	}
}
