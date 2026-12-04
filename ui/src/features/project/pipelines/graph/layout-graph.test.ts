import { describe, expect, test } from 'vitest';

import { WarehouseExpanded } from '@ui/extend/types';
import { Stage } from '@ui/gen/api/v2/models';

import { getLayoutKey, getMergeEdges, getMixingStages, layoutGraph } from './layout-graph';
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

describe('layoutGraph merging edges', () => {
  const otherWarehouse = {
    metadata: { name: 'other', uid: 'other-uid' }
  } as unknown as WarehouseExpanded;

  const fromWarehouses = (names: string[], sources: object) =>
    names.map((name) => ({ origin: { kind: 'Warehouse', name }, sources }));

  const dev = {
    metadata: { name: 'dev', uid: 'dev-uid' },
    spec: { requestedFreight: fromWarehouses(['wh', 'other'], { direct: true }) }
  } as unknown as Stage;

  const prod = (warehouseNames: string[]) =>
    ({
      metadata: { name: 'prod', uid: 'prod-uid' },
      spec: { requestedFreight: fromWarehouses(warehouseNames, { stages: ['dev'] }) }
    }) as unknown as Stage;

  const devNode = stageIndexer.index(dev);
  const prodNode = stageIndexer.index(prod([]));
  const colors = { wh: 'red', other: 'blue' };

  const layoutPipeline = (prodWarehouses: string[], mergeEdges?: boolean) =>
    layoutGraph(
      { stages: [dev, prod(prodWarehouses)] },
      { warehouses: [warehouse, otherWarehouse] },
      colors,
      true,
      mergeEdges
    ).graph;

  test('draws an edge between two Stages for each Warehouse by default', () => {
    const graph = layoutPipeline(['wh', 'other']);
    const edges = graph.outEdges(devNode, prodNode) || [];

    expect(edges.map((e) => e.name)).toEqual([
      warehouseNode,
      warehouseIndexer.index(otherWarehouse)
    ]);
    expect(edges.map((e) => graph.edge(e).edgeColor)).toEqual(['red', 'blue']);
  });

  test('draws one uncolored edge between two Stages for every Warehouse it carries', () => {
    const graph = layoutPipeline(['wh', 'other'], true);
    const edges = graph.outEdges(devNode, prodNode) || [];

    expect(edges).toHaveLength(1);
    expect(graph.edge(edges[0]).warehouseNames).toEqual(['wh', 'other']);
    expect(graph.edge(edges[0]).edgeColor).toBeUndefined();
  });

  test('keeps an edge from each Warehouse to the Stage it feeds directly', () => {
    const graph = layoutPipeline(['wh', 'other'], true);

    expect(graph.inEdges(devNode)?.map((e) => e.v)).toEqual([
      warehouseNode,
      warehouseIndexer.index(otherWarehouse)
    ]);
  });

  test('keeps the color of the one Warehouse a merged edge carries', () => {
    const graph = layoutPipeline(['other'], true);
    const edges = graph.outEdges(devNode, prodNode) || [];

    expect(edges).toHaveLength(1);
    expect(graph.edge(edges[0]).warehouseNames).toEqual(['other']);
    expect(graph.edge(edges[0]).edgeColor).toBe('blue');
  });

  test('leaves a Warehouse filtered out of the graph off a merged edge', () => {
    const graph = layoutGraph(
      { stages: [dev, prod(['wh', 'other'])] },
      {
        warehouses: [warehouse, otherWarehouse],
        ignore: (w) => w?.metadata?.name === 'other'
      },
      colors,
      true,
      true
    ).graph;
    const edges = graph.outEdges(devNode, prodNode) || [];

    expect(edges).toHaveLength(1);
    expect(graph.edge(edges[0]).warehouseNames).toEqual(['wh']);
    expect(graph.edge(edges[0]).edgeColor).toBe('red');
  });
});

describe('getMergeEdges', () => {
  // the freight of `count` Warehouses, named after `prefix`, each taken from
  // the same sources
  const freight = (count: number, sources: object, prefix = 'wh') =>
    Array.from({ length: count }, (_, i) => ({
      origin: { kind: 'Warehouse', name: `${prefix}-${i}` },
      sources
    }));

  const stageTaking = (...requestedFreight: object[][]) =>
    ({ spec: { requestedFreight: requestedFreight.flat() } }) as unknown as Stage;

  test('is off by default for up to six edges between two Stages', () => {
    expect(getMergeEdges(undefined, [stageTaking(freight(6, { stages: ['dev'] }))])).toBe(false);
  });

  test('is on by default for more than six edges between two Stages', () => {
    expect(getMergeEdges(undefined, [stageTaking(freight(7, { stages: ['dev'] }))])).toBe(true);
  });

  test('counts the edges from each upstream Stage apart', () => {
    const stage = stageTaking(
      freight(4, { stages: ['dev'] }, 'a'),
      freight(4, { stages: ['qa'] }, 'b')
    );

    expect(getMergeEdges(undefined, [stage])).toBe(false);
  });

  test('is off by default for many Warehouses that each feed Stages directly', () => {
    const pipelines = Array.from({ length: 7 }, (_, i) =>
      stageTaking(freight(1, { direct: true }, `p${i}`))
    );

    expect(
      getMergeEdges(undefined, [...pipelines, stageTaking(freight(7, { direct: true }))])
    ).toBe(false);
  });

  test("follows the user's choice whatever the edges", () => {
    expect(getMergeEdges(false, [stageTaking(freight(7, { stages: ['dev'] }))])).toBe(false);
    expect(getMergeEdges(true, [])).toBe(true);
  });
});

describe('getMixingStages', () => {
  const stageTaking = (name: string, warehouses: string[]) =>
    ({
      metadata: { name, uid: `${name}-uid` },
      spec: {
        requestedFreight: warehouses.map((w) => ({
          origin: { kind: 'Warehouse', name: w },
          sources: { direct: true }
        }))
      }
    }) as unknown as Stage;

  test('takes the Stages that take freight from more than one Warehouse', () => {
    const mixing = stageTaking('mixing', ['a', 'b']);
    const stages = [stageTaking('lone', ['a']), mixing, stageTaking('none', [])];

    expect([...getMixingStages(stages)]).toEqual([stageIndexer.index(mixing)]);
  });
});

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
