package analysisrunbatchstore

import (
	"github.com/akuity/kargo/pkg/database"
	"github.com/akuity/kargo/pkg/reconciler/nats"
)

// Events is the topic the store publishes to after each write: Created when
// an AnalysisRunBatch is created, and Updated, with the row before and
// after, when its status is written. Nothing is published when one is
// deleted, which only happens with its Stage.
//
// Delivery is best effort, so a subscriber also lists the store periodically.
var Events = nats.NewTopic[Key, database.AnalysisRunBatchRow]("AnalysisRunBatch")
