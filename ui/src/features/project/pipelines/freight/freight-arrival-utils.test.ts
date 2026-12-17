import { describe, expect, test } from 'vitest';

import { Freight } from '@ui/gen/api/v2/models';

import {
  Arrival,
  getArrival,
  isGroupArriving,
  SeenFreight,
  trackArrivals
} from './freight-arrival-utils';

const freight = (name: string, discoveredAt: string, warehouse = 'w'): Freight => ({
  metadata: { name, uid: `uid-${name}` },
  origin: { kind: 'Warehouse', name: warehouse },
  discoveredAt
});

const a = freight('a', '2026-01-01T00:00:00Z');
const b = freight('b', '2026-01-02T00:00:00Z');
const c = freight('c', '2026-01-03T00:00:00Z');
const d = freight('d', '2026-01-04T00:00:00Z');
const other = freight('other', '2026-01-05T00:00:00Z', 'other');

// `shown` is the timeline once filtered, all of `freights` unless given.
type Update = {
  freights: Freight[];
  listedWith?: string;
  shown?: (Freight & { count?: number })[];
};

// Feeds the updates through trackArrivals as the timeline would, and returns
// what arrived at each, as how it is shown arriving by freight ID.
const track = (updates: Update[]) => {
  let seen: SeenFreight | null = null;

  return updates.map(({ freights, listedWith = '', shown = freights }) => {
    const tracked = trackArrivals(seen, freights, listedWith, shown);
    seen = tracked.seen;
    return Object.fromEntries(tracked.arrivals);
  });
};

describe('trackArrivals', () => {
  const testCases: {
    name: string;
    updates: Update[];
    expected: Record<string, Arrival>[];
  }[] = [
    {
      name: 'nothing arrives on the first load',
      updates: [{ freights: [a, b] }],
      expected: [{}]
    },
    {
      name: 'freight not seen before arrives',
      updates: [{ freights: [a, b] }, { freights: [a, b, c] }],
      expected: [{}, { 'uid-c': 'slide' }]
    },
    {
      name: 'the first freight of an empty timeline arrives',
      updates: [{ freights: [] }, { freights: [a] }],
      expected: [{}, { 'uid-a': 'slide' }]
    },
    {
      name: 'freight arrives only once',
      updates: [{ freights: [a] }, { freights: [a, b] }, { freights: [a, b] }],
      expected: [{}, { 'uid-b': 'slide' }, {}]
    },
    {
      name: 'freight seen before arrives in any order without animating',
      updates: [{ freights: [a, b, c] }, { freights: [c, a, b] }],
      expected: [{}, {}]
    },
    {
      name: 'deleted freight does not make anything arrive',
      updates: [{ freights: [a, b, c] }, { freights: [a, c] }],
      expected: [{}, {}]
    },
    {
      name: 'the newest of freight arriving together slides in, and all of it flashes',
      updates: [{ freights: [a] }, { freights: [a, b, d, c] }],
      expected: [{}, { 'uid-d': 'slide', 'uid-c': 'flash', 'uid-b': 'flash' }]
    },
    {
      name: 'the newest arriving freight the timeline shows slides in, not one a filter hides',
      updates: [{ freights: [a] }, { freights: [a, b, c, d], shown: [c, b, a] }],
      expected: [{}, { 'uid-d': 'flash', 'uid-c': 'slide', 'uid-b': 'flash' }]
    },
    {
      name: 'arriving freight counted by a "+N" tile does not slide',
      updates: [{ freights: [a] }, { freights: [a, b, c], shown: [{ ...c, count: 2 }, a] }],
      expected: [{}, { 'uid-c': 'flash', 'uid-b': 'flash' }]
    },
    {
      name: 'nothing slides when a filter hides all the arriving freight',
      updates: [{ freights: [a] }, { freights: [a, b, c], shown: [a] }],
      expected: [{}, { 'uid-c': 'flash', 'uid-b': 'flash' }]
    },
    {
      name: 'widening the Warehouse filter lists freight without it arriving',
      updates: [
        { freights: [a, b], listedWith: 'w' },
        { freights: [a, b, other], listedWith: '' }
      ],
      expected: [{}, {}]
    },
    {
      name: 'freight arrives again after the Warehouse filter changes',
      updates: [
        { freights: [a], listedWith: 'w' },
        { freights: [a, other], listedWith: '' },
        { freights: [a, other, b], listedWith: '' }
      ],
      expected: [{}, {}, { 'uid-b': 'slide' }]
    }
  ];

  for (const testCase of testCases) {
    test(testCase.name, () => {
      expect(track(testCase.updates)).toEqual(testCase.expected);
    });
  }
});

describe('getArrival', () => {
  const arrivals = new Map<string, Arrival>([['uid-b', 'flash']]);

  test('returns how arriving freight is shown arriving', () => {
    expect(getArrival(b, arrivals)).toBe('flash');
  });

  test('returns nothing for freight that is not arriving', () => {
    expect(getArrival(a, arrivals)).toBeUndefined();
  });

  test('returns nothing for a tile counting unused freight', () => {
    expect(getArrival({ ...b, count: 1 }, arrivals)).toBeUndefined();
  });
});

describe('isGroupArriving', () => {
  const arrivals = new Map<string, Arrival>([
    ['uid-c', 'flash'],
    ['uid-d', 'slide']
  ]);

  test('is true when all of the group is arriving', () => {
    expect(isGroupArriving([d, c], arrivals)).toBe(true);
  });

  test('is false when some of the group was there before', () => {
    expect(isGroupArriving([d, c, b], arrivals)).toBe(false);
  });

  test('is false for a group led by a tile counting unused freight', () => {
    expect(isGroupArriving([{ ...d, count: 2 }], arrivals)).toBe(false);
  });

  test('is false for an empty group', () => {
    expect(isGroupArriving([], arrivals)).toBe(false);
  });
});
