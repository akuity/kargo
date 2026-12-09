package verificationrolloutstore

import (
	"github.com/akuity/kargo/pkg/database"
	"github.com/akuity/kargo/pkg/reconciler/nats"
)

// Events is the topic VerificationRollout events travel on. The store
// publishes an event after each write, as soon as the write's statement
// returns, carrying the row as the database returned it: Created when a
// VerificationRollout is created, and Updated, with the row before and
// after, when its status is written. A store whose statements commit on
// their own, as the API server's do, therefore announces only committed
// writes; one bound to a transaction announces a write before it commits,
// and still does if it is rolled back (see New).
//
// The row before is read ahead of the write, not taken from it. It is the
// row the write replaced whenever the write carried the version it expected
// (see UpdateStatus). After an unconditional write it is the row as last
// read, and another write may have come between the two. A subscriber
// should treat it as a hint and read the store for what it acts on.
//
// A controller that drives VerificationRollouts subscribes to it to learn of
// new or changed ones without polling, and still lists the store
// periodically, since core NATS delivers an event only to the subscribers
// connected when it is published.
//
// Two changes are not announced. Creating a VerificationRollout asks the
// Stage's older open ones to abort, and only the new one is announced; the
// periodic list is how a controller learns of the others. And a
// VerificationRollout is never deleted on its own, only with its Stage, so
// no Deleted event is published.
var Events = nats.NewTopic[Key, database.VerificationRolloutRow]("VerificationRollout")
