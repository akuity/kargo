import { CSSProperties } from 'react';

// opaqueEdgeStyle draws an edge opaque in the color it shows see-through: its
// stroke mixed with the canvas under it in the proportion of its opacity. An
// edge with no stroke of its own is left as it is.
export const opaqueEdgeStyle = (style: CSSProperties = {}): CSSProperties => {
  if (!style.stroke) {
    return style;
  }

  const percent = Math.round(Number(style.strokeOpacity ?? 1) * 100);

  return {
    ...style,
    stroke: `color-mix(in srgb, ${style.stroke} ${percent}%, var(--kargo-color-bg-layout, #f7f8fa))`,
    strokeOpacity: 1
  };
};
