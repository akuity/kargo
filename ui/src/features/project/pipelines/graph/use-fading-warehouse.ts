import { useEffect, useState } from 'react';

// useFadingWarehouse is the Warehouse whose edges are fading back from a
// hover: the one last hovered, for fadeMs after the pointer leaves it, and
// null once that is over or while it is hovered again.
export const useFadingWarehouse = (hovered: string | null, fadeMs: number): string | null => {
  const [lastHovered, setLastHovered] = useState(hovered);
  // a new object each time a Warehouse is left, so that leaving the same one
  // again restarts its fade
  const [fading, setFading] = useState<{ name: string } | null>(null);

  // Set while rendering rather than in an effect, so that no render shows
  // the Warehouse left as neither hovered nor fading.
  if (hovered !== lastHovered) {
    setLastHovered(hovered);

    if (lastHovered) {
      setFading({ name: lastHovered });
    }
  }

  useEffect(() => {
    if (!fading) {
      return;
    }

    const timer = setTimeout(() => setFading(null), fadeMs);
    return () => clearTimeout(timer);
  }, [fading, fadeMs]);

  return fading && fading.name !== hovered ? fading.name : null;
};
