package verificationrolloutstore

import (
	"github.com/akuity/kargo/pkg/database"
	"github.com/akuity/kargo/pkg/reconciler/nats"
)

// Events is the topic VerificationRollout events travel on. The store
// publishes an event after each committed write, carrying the row as the
// database returned it: Created when a VerificationRollout is created, and
// Updated, with the row before and after, when its status is written. A
// controller that drives VerificationRollouts subscribes to it to learn of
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
