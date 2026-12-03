import { createContext, useContext } from 'react';

// Shift is the usual "skip the confirmation" modifier, and unlike Alt, Ctrl or
// Cmd it changes nothing about a pointer drag on any OS.
export const instantPromoteKeyLabel = '⇧ Shift';

// A key event for Shift itself carries it too: down on keydown, up on keyup.
export const isInstantPromoteHeld = (event: Event | null) =>
  Boolean(event && 'shiftKey' in event && event.shiftKey);

// Only a pointer drag can promote instantly. A keyboard drag also ends on Tab,
// so Shift+Tab, to move focus back, would drop and promote without review.
export const canPromoteInstantly = (activatorEvent: Event | null) =>
  !activatorEvent?.type.startsWith('key');

export const dropToPromoteTitle = (controlFlow: boolean, instant: boolean) => {
  const title = controlFlow ? 'Drop to promote downstream' : 'Drop to promote';

  return instant ? `${title} instantly` : title;
};

// always false outside a drag
export const InstantPromoteContext = createContext(false);

export const useInstantPromoteHeld = () => useContext(InstantPromoteContext);
