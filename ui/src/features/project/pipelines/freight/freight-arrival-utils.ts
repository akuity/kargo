import { Freight } from '@ui/gen/api/v2/models';

import { getFreightDiscoveredAt } from './get-freight-discovered-at';

// How long a piece of freight stays marked as arriving: until the last of its
// animations, the flash (from 420ms until 1760ms), has finished.
export const ARRIVAL_DURATION_MS = 1800;

export const freightId = (freight: Freight) =>
  freight?.metadata?.uid || freight?.metadata?.name || '';

// The freight the timeline has seen, and the server-side Warehouse filter it
// was listed with.
export type SeenFreight = {
  ids: Set<string>;
  listedWith: string;
};

const newestFirst = (a: Freight, b: Freight) =>
  (getFreightDiscoveredAt(b)?.getTime() || 0) - (getFreightDiscoveredAt(a)?.getTime() || 0);

// How a piece of freight is shown arriving: the newest of freight arriving
// together that the timeline shows slides in, and all of it flashes.
export type Arrival = 'slide' | 'flash';

// trackArrivals returns the freight in `freights` that `seen` does not hold,
// each mapped by ID to how it is shown arriving. It also returns what has now
// been seen. Nothing arrives on the first load, when nothing has been seen
// yet, or when the server-side Warehouse filter changes, which lists freight
// that was there all along. The card that slides in is picked from `shown`,
// the timeline's cards once filtered, so that it is not one a filter hides.
export const trackArrivals = (
  seen: SeenFreight | null,
  freights: Freight[],
  listedWith: string,
  shown: (Freight & { count?: number })[]
): { seen: SeenFreight; arrivals: Map<string, Arrival> } => {
  const next = { ids: new Set(freights.map(freightId)), listedWith };

  if (!seen || seen.listedWith !== listedWith) {
    return { seen: next, arrivals: new Map() };
  }

  const arrived = freights.filter(
    (freight) => freightId(freight) && !seen.ids.has(freightId(freight))
  );
  const arrivedIds = new Set(arrived.map(freightId));

  // A "+N" tile is a copy of the first freight it counts, and never slides.
  const [sliding] = shown
    .filter((freight) => !freight.count && arrivedIds.has(freightId(freight)))
    .sort(newestFirst);

  return {
    seen: next,
    arrivals: new Map(
      arrived.map((freight) => [
        freightId(freight),
        sliding && freightId(freight) === freightId(sliding) ? 'slide' : 'flash'
      ])
    )
  };
};

// getArrival returns how a piece of freight is shown arriving, or undefined
// when it is not. A "+N" tile standing in for unused freight never is.
export const getArrival = (
  freight: Freight & { count?: number },
  arrivals: Map<string, Arrival>
): Arrival | undefined => (freight.count ? undefined : arrivals.get(freightId(freight)));

// isGroupArriving tells whether a Warehouse group arrives with its freight,
// which it does when all of its freight is arriving.
export const isGroupArriving = (
  freights: (Freight & { count?: number })[],
  arrivals: Map<string, Arrival>
) => freights.length > 0 && freights.every((freight) => getArrival(freight, arrivals));
