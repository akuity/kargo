import { graphlib, Node } from '@dagrejs/dagre';

import { Stage } from '@ui/gen/api/v2/models';

import { stackedIndexer, stageIndexer } from './node-indexer';
import { stackedLabelling } from './node-labeling';
import { stackSizer } from './node-sizer';

// stackNodes replaces the Stages after each of afterNodes with a stack. The
// graph is expected laid out already: each stack is placed in it among the
// Stages it replaces (see placeStack), and every other node keeps its place,
// so stacking or expanding Stages moves nothing else.
export const stackNodes = (
  afterNodes: string[],
  graph: graphlib.Graph,
  stageByName: Record<string, Stage>,
  maxStageHeight: number
): graphlib.Graph => {
  if (afterNodes.length === 0) {
    return graph;
  }

  const processedParents = new Set<string>();
  const visited = new Set<string>();
  // the nodes feeding the Stages stacked under each parent, such as a sibling
  // of it that promotes to the same Stages
  const feedersByParent = new Map<string, Set<string>>();
  const spotsByParent = new Map<string, Node[]>();
  // the parent of the stack each Stage stacked away went into
  const stackedUnder = new Map<string, string>();

  // @ts-expect-error it is string array
  const traverseQueue: string[] = [...graph.sources()];

  while (traverseQueue.length > 0) {
    const currentNode = traverseQueue.shift();

    if (currentNode && !visited.has(currentNode)) {
      visited.add(currentNode);

      for (const successor of (graph.successors(currentNode) || []) as string[]) {
        if (afterNodes.includes(successor)) {
          if (processedParents.has(successor)) {
            continue;
          }
          processedParents.add(successor);

          const actualNode = graph.successors(successor)?.[0] as string;

          if (!actualNode) {
            continue;
          }

          // where the Stages right after the parent were laid out, for the
          // stack to be placed by once they are gone
          spotsByParent.set(
            successor,
            ((graph.successors(successor) || []) as string[]).map((n) => graph.node(n))
          );

          const successors = getAllSuccessors(successor, graph);
          const index = stackedIndexer.index(successor);
          const feeders = new Set<string>();

          for (const s of successors) {
            if (!stackedIndexer.is(s)) {
              for (const p of (graph.predecessors(s) || []) as string[]) {
                feeders.add(p);
              }
              graph.removeNode(s);
              visited.add(s);
              stackedUnder.set(s, successor);
            }
          }

          feedersByParent.set(successor, feeders);

          graph.setNode(index, {
            ...stackedLabelling.label(
              stageByName[stageIndexer.getStageName(successor)],
              successor,
              successors.size,
              stackedStageNames(graph, successors)
            ),
            ...stackSizer.size(),
            height: maxStageHeight
          });

          graph.setEdge(successor, index);

          continue;
        }

        if (!visited.has(successor)) {
          traverseQueue.push(successor);
        }
      }
    }
  }

  // Stages stacked away take their edges with them, so every node still
  // drawn that fed them is pointed at their stack instead. Otherwise a
  // sibling of the stacked parent sharing its downstream Stages would be left
  // with no edge out, as if nothing came after it.
  for (const [parent, feeders] of feedersByParent) {
    const index = stackedIndexer.index(parent);

    // A stack whose parent was itself stacked away, under a Stage further
    // up, goes with it. The nodes that fed its Stages now feed the stack that
    // took its parent in, which comes later here, so they are pointed at that
    // stack instead of being left with no edge out.
    if (!graph.hasNode(parent)) {
      const enclosing = feedersByParent.get(stackedUnder.get(parent) || '');
      feeders.forEach((feeder) => enclosing?.add(feeder));
      graph.removeNode(index);
      continue;
    }

    for (const feeder of feeders) {
      if (graph.hasNode(feeder) && !stackedIndexer.is(feeder)) {
        graph.setEdge(feeder, index);
      }
    }

    placeStack(graph, index, spotsByParent.get(parent) || []);
  }

  return graph;
};

// how far a stack is kept from any node still drawn. Stages are drawn a
// little taller than they are laid out.
const MIN_GAP = 20;

// placeStack puts a stack in the column of the Stages after its parent, level
// with the middle of the nodes feeding it. Should a node still drawn be in the
// way there, it takes the place of the Stage after its parent nearest that
// middle instead: smaller than that Stage, it fits in the room it leaves.
const placeStack = (graph: graphlib.Graph, index: string, spots: Node[]) => {
  const stack = graph.node(index);
  const { width, height } = stackSizer.size();
  const feeders = ((graph.predecessors(index) || []) as string[]).map((f) => graph.node(f));

  const middle = feeders.reduce((sum, f) => sum + f.y, 0) / feeders.length;
  stack.x = Math.min(...spots.map((s) => s.x - s.width / 2)) + width / 2;
  stack.y = middle;

  const inTheWay = graph.nodes().some((n) => {
    const node = graph.node(n);
    return (
      n !== index &&
      Math.abs(node.x - stack.x) < (node.width + width) / 2 + MIN_GAP &&
      Math.abs(node.y - stack.y) < (node.height + height) / 2 + MIN_GAP
    );
  });

  if (inTheWay) {
    const spot = spots.reduce((a, b) => (Math.abs(b.y - middle) < Math.abs(a.y - middle) ? b : a));
    stack.x = spot.x - spot.width / 2 + width / 2;
    stack.y = spot.y;
  }
};

// nodesOnlyIntoStacks is the nodes every edge out of which ends at a stack:
// all that comes after them is stacked already, so they have nothing left to
// stack. A node with an edge to anything else drawn has.
export const nodesOnlyIntoStacks = (edges: { source: string; target: string }[]): Set<string> => {
  const intoStacks = new Set<string>();
  const elsewhere = new Set<string>();

  for (const edge of edges) {
    (stackedIndexer.is(edge.target) ? intoStacks : elsewhere).add(edge.source);
  }

  return new Set([...intoStacks].filter((source) => !elsewhere.has(source)));
};

// stackedStageNames names the Stages a stack replaces. A stack among them, of
// a Stage stacked before its parent was, goes with that parent, so the Stages
// it had replaced are named here instead, or they would be counted nowhere.
const stackedStageNames = (graph: graphlib.Graph, successors: Set<string>): string[] => [
  ...new Set(
    [...successors].flatMap((s) =>
      stackedIndexer.is(s)
        ? ((graph.node(s) as { stageNames?: string[] }).stageNames ?? [])
        : [stageIndexer.getStageName(s)]
    )
  )
];

const getAllSuccessors = (afterNode: string, graph: graphlib.Graph) => {
  const successors = new Set<string>();
  const visited = new Set<string>();

  const traverseQueue: string[] = [afterNode];

  while (traverseQueue.length > 0) {
    const currentNode = traverseQueue.shift();

    if (currentNode) {
      for (const successor of graph.successors(currentNode) || []) {
        successors.add(successor);

        if (!visited.has(successor)) {
          traverseQueue.push(successor);
          visited.add(successor);
        }
      }
    }
  }

  return successors;
};
