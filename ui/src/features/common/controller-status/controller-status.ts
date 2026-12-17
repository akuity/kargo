import { Heartbeat, HeartbeatStatus } from '@ui/gen/api/v2/models';
import { getControllerHeartbeatsResponse } from '@ui/gen/api/v2/system/system';

export type ControllerStatus = {
  controllerName: string;
  isControllerDead: boolean;
};

// getControllerStatus resolves which controller reconciles a resource on the
// given shard (the shard itself, or — when empty — the cluster's default
// controller name) and reports whether that controller's heartbeat indicates
// it is dead.
//
// Treatment of missing heartbeats: Kargo controllers always produce
// heartbeats, so once the heartbeats query has resolved, absence of an entry
// for a controller name means that controller is dead or nonexistent. While
// the query is still in flight `heartbeats` is undefined, and this reports
// isControllerDead=false to avoid flashing every resource as failed during
// initial page load.
export const getControllerStatus = (
  shard: string | undefined,
  heartbeats: Record<string, Heartbeat> | undefined,
  defaultControllerName: string | undefined
): ControllerStatus => {
  const controllerName = shard || defaultControllerName || '';

  if (!heartbeats) {
    return { controllerName, isControllerDead: false };
  }

  // own entries only: a shard named after an Object.prototype member, such as
  // "constructor", must not find one there
  const heartbeat = Object.hasOwn(heartbeats, controllerName)
    ? heartbeats[controllerName]
    : undefined;

  return {
    controllerName,
    isControllerDead: !heartbeat || heartbeat.status === HeartbeatStatus.StatusDead
  };
};

// How often a page re-reads controller heartbeats. Stages and Warehouses
// arrive by watch, but heartbeats are only ever read, so a page that read them
// once would go on reporting the controllers as they were when it loaded: a
// controller started after that is shown dead or nonexistent for as long as
// the page stays open, even while it reconciles everything on it. A controller
// renews its heartbeat every 40s by default (a third of a 120s TTL), so reading
// every 30s shows a controller that has come up or gone silent within about one
// renewal of it doing so.
export const HEARTBEATS_POLL_INTERVAL_MS = 30_000;

export const selectControllerLiveness = (response: getControllerHeartbeatsResponse) => ({
  defaultController: response.data?.defaultController,
  heartbeats: Object.fromEntries(
    Object.entries(response.data?.heartbeats ?? {}).map(([name, heartbeat]) => [
      name,
      { controller: heartbeat.controller, status: heartbeat.status }
    ])
  ) as Record<string, Heartbeat>
});

// Where the docs explain shards and the controller each one is reconciled by.
export const shardsDocsURL = 'https://docs.kargo.io/operator-guide/architecture/#topology';

export const deadControllerReason = (controllerName: string) =>
  controllerName
    ? `Controller '${controllerName}' is dead or nonexistent`
    : 'The default controller is dead or nonexistent';
