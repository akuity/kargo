import { describe, expect, test } from 'vitest';

import { edgeCarriesWarehouse, opaqueEdgeStyle } from './edge-style';

describe('edgeCarriesWarehouse', () => {
  test.each([
    {
      name: 'an edge drawn for the Warehouse carries it',
      data: { warehouseName: 'wh' },
      expected: true
    },
    {
      name: 'an edge drawn for another Warehouse does not carry it',
      data: { warehouseName: 'other' },
      expected: false
    },
    {
      name: "an edge drawn for no Warehouse, such as a subscription's, does not carry it",
      data: {},
      expected: false
    },
    {
      name: 'a merged edge carries every Warehouse it records',
      data: { warehouseNames: ['other', 'wh'] },
      expected: true
    },
    {
      name: 'a merged edge does not carry a Warehouse it does not record',
      data: { warehouseNames: ['other'] },
      expected: false
    }
  ])('$name', ({ data, expected }) => {
    expect(edgeCarriesWarehouse({ data }, 'wh')).toBe(expected);
  });
});

describe('opaqueEdgeStyle', () => {
  test('mixes the stroke with the canvas in the proportion of its opacity', () => {
    expect(opaqueEdgeStyle({ stroke: '#9ca3af', strokeOpacity: 0.3, strokeWidth: 4 })).toEqual({
      stroke: 'color-mix(in srgb, #9ca3af 30%, var(--kargo-color-bg-layout, #f2f3f6))',
      strokeOpacity: 1,
      strokeWidth: 4
    });
  });

  test('mixes a stroke given as a CSS variable', () => {
    expect(opaqueEdgeStyle({ stroke: 'var(--kargo-color-info)', strokeOpacity: 0.7 }).stroke).toBe(
      'color-mix(in srgb, var(--kargo-color-info) 70%, var(--kargo-color-bg-layout, #f2f3f6))'
    );
  });

  test("drops a highlighted edge's glow", () => {
    const style = opaqueEdgeStyle({
      stroke: '#22c55e',
      strokeOpacity: 0.6,
      filter: 'drop-shadow(0 0 7px #22c55e50)'
    });

    expect(style).toHaveProperty('filter', undefined);
    expect(style.stroke).toBe(
      'color-mix(in srgb, #22c55e 60%, var(--kargo-color-bg-layout, #f2f3f6))'
    );
  });

  test('keeps the whole stroke of an edge with no opacity', () => {
    expect(opaqueEdgeStyle({ stroke: 'red' }).stroke).toBe(
      'color-mix(in srgb, red 100%, var(--kargo-color-bg-layout, #f2f3f6))'
    );
  });

  test('leaves an edge with no stroke of its own as it is', () => {
    expect(opaqueEdgeStyle({ strokeOpacity: 0.3 })).toEqual({ strokeOpacity: 0.3 });
    expect(opaqueEdgeStyle(undefined)).toEqual({});
  });
});
