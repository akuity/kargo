import { graphlib } from '@dagrejs/dagre';
import { describe, expect, test, vi } from 'vitest';

import { Stage } from '@ui/gen/api/v2/models';

import { stackedIndexer } from './node-indexer';
import { nodesOnlyIntoStacks, stackNodes } from './stack-nodes';

const stageId = (name: string) => `stage/${name}-uid/${name}`;

const buildFanOutFanInGraph = () => {
  const graph = new graphlib.Graph();

  const edges: [string, string][] = [
    ['warehouse', 'parent'],
    ['parent', 'a1'],
    ['parent', 'a2'],
    ['a1', 'b'],
    ['a2', 'b'],
    ['b', 'c1'],
    ['b', 'c2'],
    ['c1', 'd'],
    ['c2', 'd'],
    ['d', 'e1'],
    ['d', 'e2'],
    ['e1', 'f'],
    ['e2', 'f']
  ];

  for (const [from, to] of edges) {
    const source = from === 'warehouse' ? from : stageId(from);
    graph.setNode(source, {});
    graph.setNode(stageId(to), {});
    graph.setEdge(source, stageId(to));
  }

  return graph;
};

// buildLaidOutGraph builds a graph as dagre leaves it, every node at a
// position and of the size of a Stage.
const buildLaidOutGraph = (positions: [string, number, number][], edges: [string, string][]) => {
  const graph = new graphlib.Graph();

  for (const [node, x, y] of positions) {
    graph.setNode(node, { x, y, width: 300, height: 200 });
  }

  for (const [from, to] of edges) {
    graph.setEdge(from, to);
  }

  return graph;
};

const stageByName: Record<string, Stage> = {
  parent: {
    metadata: { name: 'parent' },
    spec: { requestedFreight: [{ origin: { kind: 'Warehouse', name: 'warehouse' } }] }
  } as Stage
};

describe('stackNodes', () => {
  test('expands each converged node once in fan-out/fan-in graphs', () => {
    const graph = buildFanOutFanInGraph();
    const successorsSpy = vi.spyOn(graph, 'successors');

    stackNodes([stageId('parent')], graph, stageByName, 200);

    const callsFor = (name: string) =>
      successorsSpy.mock.calls.filter(([node]) => node === stageId(name)).length;

    expect(callsFor('b')).toBe(1);
    expect(callsFor('d')).toBe(1);
    expect(callsFor('f')).toBe(1);
  });

  test('skips a queued node that stacking removes', () => {
    const graph = new graphlib.Graph();
    const parent = stageId('parent');
    const shared = stageId('shared');

    graph.setNode('source-a', {});
    graph.setNode('source-b', {});
    graph.setNode(parent, {});
    graph.setNode(shared, {});
    graph.setEdge('source-a', shared);
    graph.setEdge('source-b', parent);
    graph.setEdge(parent, shared);

    const successorsSpy = vi.spyOn(graph, 'successors');

    stackNodes([parent], graph, stageByName, 200);

    const sharedCalls = successorsSpy.mock.calls.filter(([node]) => node === shared);
    expect(sharedCalls).toHaveLength(1);
  });

  test('links the stack from every node that fed the Stages stacked away', () => {
    const graph = new graphlib.Graph();
    const parent = stageId('parent');
    const sibling = stageId('sibling');
    const stacked = stackedIndexer.index(parent);

    const edges: [string, string][] = [
      ['warehouse', stageId('test')],
      [stageId('test'), parent],
      [stageId('test'), sibling],
      [parent, stageId('shared')],
      [sibling, stageId('shared')],
      [stageId('shared'), stageId('after')],
      ['other-warehouse', stageId('after')]
    ];

    for (const [from, to] of edges) {
      graph.setNode(from, {});
      graph.setNode(to, {});
      graph.setEdge(from, to);
    }

    stackNodes([parent], graph, stageByName, 200);

    expect(graph.nodes().sort()).toEqual(
      ['warehouse', 'other-warehouse', stageId('test'), parent, sibling, stacked].sort()
    );
    expect(graph.predecessors(stacked)?.sort()).toEqual(
      [parent, sibling, 'other-warehouse'].sort()
    );
    expect(graph.node(stacked)).toMatchObject({
      value: 2,
      parentNodeId: parent,
      stageNames: ['shared', 'after']
    });
  });

  test('drops the stack of a parent stacked away under another, keeping its feeders', () => {
    const graph = new graphlib.Graph();
    const [a, b, c, d] = ['a', 'b', 'c', 'd'].map(stageId);

    // w2 comes first among the sources, so c is stacked before a, whose
    // stack then takes c in. w3 feeds d, stacked under c, alone.
    const edges: [string, string][] = [
      ['w2', c],
      ['w', a],
      [a, b],
      [b, c],
      [c, d],
      ['w3', d]
    ];

    for (const [from, to] of edges) {
      graph.setNode(from, {});
      graph.setNode(to, {});
      graph.setEdge(from, to);
    }

    stackNodes([a, c], graph, stageByName, 200);

    expect(graph.nodes().sort()).toEqual(['w2', 'w', 'w3', a, stackedIndexer.index(a)].sort());
    // w3 fed c's stack, so it feeds the stack that took c in
    expect(graph.predecessors(stackedIndexer.index(a))?.sort()).toEqual([a, 'w2', 'w3'].sort());
    // d, stacked under c first, is named by a's stack, which took c's in
    expect(graph.node(stackedIndexer.index(a))).toMatchObject({ stageNames: ['b', 'c', 'd'] });
  });

  test('replaces all downstream nodes with a single stack of the correct count', () => {
    const graph = buildFanOutFanInGraph();
    const parent = stageId('parent');
    const stacked = stackedIndexer.index(parent);

    stackNodes([parent], graph, stageByName, 200);

    expect(graph.nodes().sort()).toEqual(['warehouse', parent, stacked].sort());
    expect(graph.successors(parent)).toEqual([stacked]);
    expect(graph.node(stacked)).toMatchObject({
      value: 9,
      id: 'warehouse',
      parentNodeId: parent,
      height: 200
    });
  });

  test('places the stack level with the middle of its feeders', () => {
    const [staging, abA, abB, prod] = ['staging', 'ab-a', 'ab-b', 'prod'].map(stageId);

    // staging fans out to two Stages, above and below it, that join again
    const graph = buildLaidOutGraph(
      [
        ['warehouse', 100, 300],
        [staging, 550, 300],
        [abA, 1000, 100],
        [abB, 1000, 500],
        [prod, 1450, 300]
      ],
      [
        ['warehouse', staging],
        [staging, abA],
        [staging, abB],
        [abA, prod],
        [abB, prod]
      ]
    );

    stackNodes([staging], graph, stageByName, 200);

    // ab-a's left edge, 850, and half the stack's width
    expect(graph.node(stackedIndexer.index(staging))).toMatchObject({ x: 1000, y: 300 });
  });

  test('places the stack where a Stage it replaces was when one drawn is in the way', () => {
    const [apac, gov, prodApac, global, prodGov] = [
      'apac',
      'gov',
      'prod-apac',
      'global',
      'prod-gov'
    ].map(stageId);

    // both regions promote to their own prod and to one global, so the
    // stack's feeders are level, in the middle, with prod-gov, which stays
    // drawn
    const graph = buildLaidOutGraph(
      [
        ['warehouse', 100, 300],
        [apac, 550, 100],
        [gov, 550, 500],
        [prodApac, 1000, 100],
        [prodGov, 1000, 300],
        [global, 1000, 700]
      ],
      [
        ['warehouse', apac],
        ['warehouse', gov],
        [apac, prodApac],
        [apac, global],
        [gov, global],
        [gov, prodGov]
      ]
    );

    stackNodes([apac], graph, stageByName, 200);

    // where prod-apac, the nearer of the two to the middle, was
    expect(graph.node(stackedIndexer.index(apac))).toMatchObject({ x: 1000, y: 100 });
    expect(graph.node(prodGov)).toMatchObject({ x: 1000, y: 300 });
  });
});

describe('nodesOnlyIntoStacks', () => {
  test('gives the nodes every edge out of which ends at a stack', () => {
    const stack = stackedIndexer.index(stageId('parent'));

    const edges = [
      // stacked from: its only edge is into its stack
      { source: stageId('parent'), target: stack },
      // a sibling feeding the same stack, and nothing else
      { source: stageId('sibling'), target: stack },
      // a sibling feeding the stack and a Stage still drawn
      { source: stageId('other'), target: stack },
      { source: stageId('other'), target: stageId('drawn') },
      // no stack at all
      { source: 'warehouse', target: stageId('parent') }
    ];

    expect([...nodesOnlyIntoStacks(edges)].sort()).toEqual(
      [stageId('parent'), stageId('sibling')].sort()
    );
  });
});
