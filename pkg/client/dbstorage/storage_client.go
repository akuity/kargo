// Package dbstorage implements storage access, as pkg/client/storage does,
// with Freight kept in the database rather than in Kubernetes.
package dbstorage

import (
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/akuity/kargo/pkg/database"
	"github.com/akuity/kargo/pkg/event"
	"github.com/akuity/kargo/pkg/namer"
)

// Client implements interfaces to access storage. Freight is read from and
// written to the database; the Kubernetes client is used for what is still
// kept in Kubernetes, such as Stages.
type Client struct {
	client      client.Client
	eventSender event.Sender
	db          *database.Queries
	// aliasNamer generates the aliases of Freight created without one.
	aliasNamer namer.Namer
}

func NewStorageClient(
	cl client.Client,
	eventSender event.Sender,
	db *database.Queries,
	aliasNamer namer.Namer,
) *Client {
	// FIXME: enforce no nil pointer ref for DB and namer
	return &Client{
		client:      cl,
		eventSender: eventSender,
		db:          db,
		aliasNamer:  aliasNamer,
	}
}
