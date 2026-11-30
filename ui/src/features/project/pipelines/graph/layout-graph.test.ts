import { describe, expect, test } from 'vitest';

import { WarehouseExpanded } from '@ui/extend/types';
import { Stage } from '@ui/gen/api/v2/models';

import { layoutGraph } from './layout-graph';
import { repoSubscriptionIndexer, stageIndexer, warehouseIndexer } from './node-indexer';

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

const warehouseNode = warehouseIndexer.index(warehouse);

const layout = (hideSubscriptions?: boolean) =>
  layoutGraph({ stages: [stage] }, { warehouses: [warehouse] }, undefined, hideSubscriptions).graph;

describe('layoutGraph', () => {
  test('draws every subscription by default, feeding its Warehouse', () => {
    const graph = layout();
    const subscriptionNodes = graph.nodes().filter((id) => repoSubscriptionIndexer.is(id));

    expect(subscriptionNodes).toHaveLength(2);
    expect(graph.predecessors(warehouseNode)).toEqual(subscriptionNodes);
  });

  test('hiding subscriptions keeps their Warehouse and the Stages it feeds', () => {
    const graph = layout(true);

    expect(graph.nodes().filter((id) => repoSubscriptionIndexer.is(id))).toHaveLength(0);
    expect(graph.hasNode(warehouseNode)).toBe(true);
    expect(graph.predecessors(warehouseNode)).toEqual([]);
    expect(graph.successors(warehouseNode)).toEqual([stageIndexer.index(stage)]);
  });
});
