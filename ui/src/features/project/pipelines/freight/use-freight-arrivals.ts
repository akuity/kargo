import { useEffect, useLayoutEffect, useRef, useState } from 'react';

import { Freight } from '@ui/gen/api/v2/models';

import { Arrival, ARRIVAL_DURATION_MS, SeenFreight, trackArrivals } from './freight-arrival-utils';

// useFreightArrivals maps the freight that arrives while the timeline is open,
// by ID, to how it is shown arriving, until its animation has finished. Pass
// all the freight the page listed, not the filtered timeline: what a filter
// hides or paging reveals has not arrived. `shown` is the filtered timeline,
// which the card that slides in is picked from. `listedWith` names the
// server-side Warehouse filter the freight was listed with, and nothing is
// tracked until `loaded`, so that only freight listed after the first
// successful load can arrive. Freight that arrives while `animate` is false,
// out of sight, is seen without being marked.
export const useFreightArrivals = (
  freights: Freight[],
  shown: (Freight & { count?: number })[],
  listedWith: string,
  loaded: boolean,
  animate: boolean
): Map<string, Arrival> => {
  const seenRef = useRef<SeenFreight | null>(null);
  const timersRef = useRef(new Set<ReturnType<typeof setTimeout>>());
  const [arrivals, setArrivals] = useState<Map<string, Arrival>>(() => new Map());

  // A layout effect, so that freight is marked as arriving before its card is
  // first painted, rather than showing for a frame and then making room.
  useLayoutEffect(() => {
    if (!loaded) {
      return;
    }

    const tracked = trackArrivals(seenRef.current, freights, listedWith, shown);
    seenRef.current = tracked.seen;

    if (tracked.arrivals.size === 0 || !animate) {
      return;
    }

    setArrivals((prev) => new Map([...prev, ...tracked.arrivals]));

    const timer = setTimeout(() => {
      timersRef.current.delete(timer);
      setArrivals((prev) => {
        const next = new Map(prev);
        for (const id of tracked.arrivals.keys()) {
          next.delete(id);
        }
        return next;
      });
    }, ARRIVAL_DURATION_MS);
    timersRef.current.add(timer);
  }, [freights, shown, listedWith, loaded, animate]);

  useEffect(() => {
    const timers = timersRef.current;
    return () => {
      for (const timer of timers) {
        clearTimeout(timer);
      }
      timers.clear();
    };
  }, []);

  return arrivals;
};
