import { describe, expect, test } from 'vitest';

import { WarehouseExpanded } from '@ui/extend/types';
import { Stage } from '@ui/gen/api/v2/models';

import { getLayoutKey } from './layout-graph';

const warehouse = {
  metadata: { name: 'wh', uid: 'wh-uid' },
  spec: {
    subscriptions: [
      { image: { repoURL: 'ghcr.io/example/app' } },
      { git: { repoURL: 'https://github.com/example/repo' } }
    ]
  }
} as unknown as WarehouseExpanded;

const stage = {
  metadata: { name: 'test', uid: 'test-uid' },
  spec: {
    requestedFreight: [{ origin: { kind: 'Warehouse', name: 'wh' }, sources: { direct: true } }]
  }
} as unknown as Stage;

describe('getLayoutKey', () => {
  const key = getLayoutKey([stage], [warehouse]);

  test("stays the same as a Stage's or Warehouse's status changes", () => {
    const promoted = { ...stage, status: { health: { status: 'Healthy' } } } as unknown as Stage;
    const discovered = {
      ...warehouse,
      status: { lastHandledRefresh: 'now' }
    } as unknown as WarehouseExpanded;

    expect(getLayoutKey([promoted], [discovered])).toBe(key);
  });

  test('changes as a Stage is added or deleted', () => {
    const added = { ...stage, metadata: { name: 'prod', uid: 'prod-uid' } } as unknown as Stage;

    expect(getLayoutKey([stage, added], [warehouse])).not.toBe(key);
    expect(getLayoutKey([], [warehouse])).not.toBe(key);
  });

  test('changes as a Warehouse is added or deleted', () => {
    const added = {
      ...warehouse,
      metadata: { name: 'other', uid: 'other-uid' }
    } as unknown as WarehouseExpanded;

    expect(getLayoutKey([stage], [warehouse, added])).not.toBe(key);
    expect(getLayoutKey([stage], [])).not.toBe(key);
  });

  test("changes as a Stage's sources are edited", () => {
    const edited = {
      ...stage,
      spec: {
        requestedFreight: [
          { origin: { kind: 'Warehouse', name: 'wh' }, sources: { stages: ['dev'] } }
        ]
      }
    } as unknown as Stage;

    expect(getLayoutKey([edited], [warehouse])).not.toBe(key);
  });

  test("changes as a Warehouse's subscriptions are edited", () => {
    const edited = {
      ...warehouse,
      spec: { subscriptions: [{ image: { repoURL: 'ghcr.io/example/other' } }] }
    } as unknown as WarehouseExpanded;

    expect(getLayoutKey([stage], [edited])).not.toBe(key);
  });
});
