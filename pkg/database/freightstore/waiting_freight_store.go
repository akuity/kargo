package freightstore

import (
	"context"
	"fmt"
	"time"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/client/dataplane/freightclient"
	"github.com/akuity/kargo/pkg/database"
	"github.com/akuity/kargo/pkg/event"
	"github.com/akuity/kargo/pkg/namer"
)

type waitingStore struct {
	backingStore Store
	isReady      bool
	readyFun     func(ctx context.Context) (bool, error)
}

// waitingStore implements Store by waiting for isReady to be true and passing calls through to the backingStore
var _ Store = (*waitingStore)(nil)

var ErrStoreNotReady = apierrors.NewServiceUnavailable("freight store is not ready yet")

// NewWaitingForMigrationStore returns a freight store
// which returns ErrStoreNotReady for freight operations until migration is finished.
// TODO: we might also implement a wait here, but it's more prone to deadlocks.
// eventSender is optional, events will not be emitted if it's nil.
// aliasNamer is optional, default alias namer will be used if it's nil.
func NewWaitingForMigrationStore(
	cl client.Client,
	eventSender event.Sender,
	db *database.Queries,
	aliasNamer namer.Namer,
) Store {
	return &waitingStore{
		backingStore: newFreightStore(cl, eventSender, db, aliasNamer),
		isReady:      false,
		readyFun: func(ctx context.Context) (bool, error) {
			return migrationDone(ctx, db)
		},
	}
}

func (store *waitingStore) checkReady(ctx context.Context) error {
	if !store.isReady {
		ready, err := store.readyFun(ctx)
		if err != nil {
			return fmt.Errorf("error checking if store is ready: %w", err)
		}
		if ready {
			store.isReady = true
			return nil
		}
		return ErrStoreNotReady
	}
	return nil
}

func (store *waitingStore) CreateFreight(
	ctx context.Context,
	freight *kargoapi.Freight,
) (*kargoapi.Freight, bool, error) {
	err := store.checkReady(ctx)
	if err != nil {
		return nil, false, err
	}
	return store.backingStore.CreateFreight(ctx, freight)
}

func (store *waitingStore) DeleteFreight(ctx context.Context, project string, nameOrAlias string) error {
	err := store.checkReady(ctx)
	if err != nil {
		return err
	}
	return store.backingStore.DeleteFreight(ctx, project, nameOrAlias)
}

func (store *waitingStore) GetFreight(ctx context.Context, project string, name string) (*kargoapi.Freight, error) {
	err := store.checkReady(ctx)
	if err != nil {
		return nil, err
	}
	return store.backingStore.GetFreight(ctx, project, name)
}

func (store *waitingStore) GetFreightByAlias(
	ctx context.Context,
	project string, alias string,
) (*kargoapi.Freight, error) {
	err := store.checkReady(ctx)
	if err != nil {
		return nil, err
	}
	return store.backingStore.GetFreightByAlias(ctx, project, alias)
}

func (store *waitingStore) GetFreightByNameOrAlias(
	ctx context.Context,
	project, nameOrAlias string,
) (*kargoapi.Freight, error) {
	err := store.checkReady(ctx)
	if err != nil {
		return nil, err
	}
	return store.backingStore.GetFreightByNameOrAlias(ctx, project, nameOrAlias)
}

func (store *waitingStore) PatchFreightAlias(
	ctx context.Context,
	project string,
	nameOrAlias string, newAlias string,
) error {
	err := store.checkReady(ctx)
	if err != nil {
		return err
	}
	return store.backingStore.PatchFreightAlias(ctx, project, nameOrAlias, newAlias)
}

func (store *waitingStore) PatchFreightMetadata(
	ctx context.Context,
	project string, freightName string,
	metadata map[string]apiextensionsv1.JSON,
) error {
	err := store.checkReady(ctx)
	if err != nil {
		return err
	}
	return store.backingStore.PatchFreightMetadata(ctx, project, freightName, metadata)
}

func (store *waitingStore) ApproveFreight(
	ctx context.Context,
	project, stageName, nameOrAlias string,
	approvedAt time.Time,
) error {
	err := store.checkReady(ctx)
	if err != nil {
		return err
	}
	return store.backingStore.ApproveFreight(ctx, project, stageName, nameOrAlias, approvedAt)
}

func (store *waitingStore) ListFreightFromOrigin(
	ctx context.Context,
	project string, origin kargoapi.FreightOrigin,
	opts *freightclient.ListFreightFromOriginOptions,
) ([]kargoapi.Freight, error) {
	err := store.checkReady(ctx)
	if err != nil {
		return nil, err
	}
	return store.backingStore.ListFreightFromOrigin(ctx, project, origin, opts)
}

func (store *waitingStore) ClearStageFreights(ctx context.Context, project string, stageName string) error {
	err := store.checkReady(ctx)
	if err != nil {
		return err
	}
	return store.backingStore.ClearStageFreights(ctx, project, stageName)
}

func (store *waitingStore) MarkFreightsCurrentlyInStage(
	ctx context.Context,
	project string, stageName string,
	freightNames []string,
	syncTime time.Time,
) error {
	err := store.checkReady(ctx)
	if err != nil {
		return err
	}
	return store.backingStore.MarkFreightsCurrentlyInStage(ctx, project, stageName, freightNames, syncTime)
}

func (store *waitingStore) MarkFreightsVerifiedInStage(
	ctx context.Context,
	project string, stageName string,
	freightNames []string,
	verifiedAtTime time.Time,
) error {
	err := store.checkReady(ctx)
	if err != nil {
		return err
	}
	return store.backingStore.MarkFreightsVerifiedInStage(ctx, project, stageName, freightNames, verifiedAtTime)
}

func (store *waitingStore) ListFreightForWatchSeed(
	ctx context.Context,
	project string,
) ([]kargoapi.Freight, string, error) {
	err := store.checkReady(ctx)
	if err != nil {
		return nil, "", err
	}
	return store.backingStore.ListFreightForWatchSeed(ctx, project)
}

func (store *waitingStore) ListFreightWatch(
	ctx context.Context,
	project string,
	continueToken string,
) ([]FreightDBWatchEvent, string, error) {
	err := store.checkReady(ctx)
	if err != nil {
		return nil, "", err
	}
	return store.backingStore.ListFreightWatch(ctx, project, continueToken)
}
