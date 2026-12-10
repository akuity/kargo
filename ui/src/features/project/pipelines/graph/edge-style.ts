import { Edge } from '@xyflow/react';
import { CSSProperties } from 'react';

// edgeCarriesWarehouse is whether an edge carries the named Warehouse's
// freight, which makes it one that hovering the Warehouse highlights: an edge
// drawn for that Warehouse, or a merged edge between two Stages that records
// it among the Warehouses whose freight passes along it.
export const edgeCarriesWarehouse = (edge: Pick<Edge, 'data'>, warehouseName: string) =>
  edge.data?.warehouseName === warehouseName ||
  !!(edge.data?.warehouseNames as string[] | undefined)?.includes(warehouseName);

// opaqueEdgeStyle draws an edge opaque in the color it shows see-through: its
// stroke mixed with the canvas under it in the proportion of its opacity. A
// glow, such as a highlighted edge's, is dropped: it is see-through too, so
// the glows of edges running along one another, as they do into and out of a
// Stage, would add up to a brighter one there. An edge with no stroke of its
// own is left as it is.
export const opaqueEdgeStyle = (style: CSSProperties = {}): CSSProperties => {
  if (!style.stroke) {
    return style;
  }

  const percent = Math.round(Number(style.strokeOpacity ?? 1) * 100);

  return {
    ...style,
    stroke: `color-mix(in srgb, ${style.stroke} ${percent}%, var(--kargo-color-bg-layout, #f2f3f6))`,
    strokeOpacity: 1,
    filter: undefined
  };
};
