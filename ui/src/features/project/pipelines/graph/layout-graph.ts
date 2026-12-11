import { graphlib } from '@dagrejs/dagre';

import { RepoSubscription, WarehouseExpanded } from '@ui/extend/types';
import { ColorMap } from '@ui/features/stage/utils';
import { Stage, Warehouse } from '@ui/gen/api/v2/models';

import { repoSubscriptionIndexer, stageIndexer, warehouseIndexer } from './node-indexer';
import { repoSubscriptionLabelling, stageLabelling, warehouseLabelling } from './node-labeling';
import { repoSubscriptionSizer, stageSizer, warehouseSizer } from './node-sizer';

export type GraphMeta = {
  warehouse?: WarehouseExpanded;
  subscription?: RepoSubscription;
  stage?: Stage;
  subscriptionParent?: Warehouse;
  value?: number;
  id?: string;
  parentNodeId?: string;
  stageNames?: string[];
};

// Horizontal space between ranks (subscriptions, Warehouses, each tier of
// Stages); the pipeline's loading placeholder spaces its nodes the same way.
export const RANK_SEPARATION = 150;

// Past this many edges between the same two Stages, one per Warehouse, they
// crowd the graph.
const MANY_PARALLEL_EDGES = 6;

// getMergeEdges is whether the graph draws one edge between two Stages for
// every Warehouse whose freight passes along it: as the user chose, or, until
// they choose, when some two Stages would be joined by more than
// MANY_PARALLEL_EDGES edges. Each Warehouse whose freight a Stage takes from
// an upstream Stage draws an edge between the two, so an upstream Stage
// named that many times among one Stage's sources means that many edges.
export const getMergeEdges = (choice: boolean | undefined, stages: Stage[]): boolean =>
  choice ??
  stages.some((stage) => {
    const sources = (stage.spec?.requestedFreight || []).flatMap((f) => f.sources?.stages || []);
    return sources.some((s) => sources.filter((t) => t === s).length > MANY_PARALLEL_EDGES);
  });

// getMixingStages is the nodes of the Stages that take freight from more than
// one Warehouse. Step edges into them take no Warehouse's color; the rest,
// such as every edge of a pipeline fed by a single Warehouse, keep theirs.
export const getMixingStages = (stages: Stage[]): Set<string> =>
  new Set(
    stages
      .filter((stage) => (stage.spec?.requestedFreight?.length || 0) > 1)
      .map((stage) => stageIndexer.index(stage))
  );

// getLayoutKey is what the layout is built from: which Stages and Warehouses
// there are, where each Stage takes its freight from, and what each Warehouse
// subscribes to. Nothing else moves a node, such as a Stage's status, which
// the nodes take in where they are, so the layout is redone only when this
// changes.
export const getLayoutKey = (stages: Stage[], warehouses: WarehouseExpanded[]): string =>
  JSON.stringify([
    stages.map((stage) => [stage.metadata?.name, stage.spec?.requestedFreight]),
    warehouses.map((warehouse) => [warehouse.metadata?.name, warehouse.spec?.subscriptions])
  ]);

export const layoutGraph = (
  stage: {
    stages: Stage[];
    ignore?: (s: Stage) => boolean;
  },
  warehouse: {
    warehouses: WarehouseExpanded[];
    ignore?: (w: WarehouseExpanded) => boolean;
  },
  warehouseColorMap?: ColorMap,
  hideSubscriptions?: boolean,
  mergeEdges?: boolean
) => {
  const graph = new graphlib.Graph<GraphMeta>({ multigraph: true });

  graph.setGraph({ rankdir: 'LR', ranksep: RANK_SEPARATION, nodesep: 60 });
  graph.setDefaultEdgeLabel(() => ({}));

  const warehouseByName: Record<string, WarehouseExpanded> = {};
  const stageByName: Record<string, Stage> = {};

  for (const w of warehouse.warehouses) {
    warehouseByName[w?.metadata?.name || ''] = w;
  }

  for (const s of stage.stages) {
    stageByName[s?.metadata?.name || ''] = s;
  }

  const maxStageHeight = 200;

  for (const w of warehouse.warehouses) {
    if (warehouse.ignore?.(w)) {
      continue;
    }

    const warehouseNodeIndex = warehouseIndexer.index(w);
    graph.setNode(warehouseNodeIndex, {
      ...warehouseLabelling.label(w),
      ...warehouseSizer.size()
    });

    if (hideSubscriptions) {
      continue;
    }

    for (const s of w.spec?.subscriptions || []) {
      const subscriptionNodeIndex = repoSubscriptionIndexer.index(w, s);

      graph.setNode(subscriptionNodeIndex, {
        ...repoSubscriptionLabelling.label(w, s),
        ...repoSubscriptionSizer.size()
      });

      // the edge carries its subscription so it can be drawn by the state of
      // the discovery it feeds
      graph.setEdge(subscriptionNodeIndex, warehouseNodeIndex, {
        subscription: s,
        subscriptionWarehouse: w?.metadata?.name
      });
    }
  }

  for (const s of stage.stages) {
    if (stage.ignore?.(s)) {
      continue;
    }

    const stageNodeIndex = stageIndexer.index(s);

    graph.setNode(stageNodeIndex, {
      ...stageLabelling.label(s),
      ...stageSizer.size(),
      height: maxStageHeight
    });

    for (const requestedOrigin of s.spec?.requestedFreight || []) {
      const warehouseName = requestedOrigin?.origin?.name || '';

      const warehouseData = warehouseByName[warehouseName];

      if (warehouse.ignore?.(warehouseData)) {
        continue;
      }

      const warehouseNodeIndex = warehouseIndexer.index(warehouseByName[warehouseName]);

      const edgeColor = warehouseColorMap?.[warehouseName];

      if (requestedOrigin?.sources?.direct) {
        graph.setEdge(warehouseNodeIndex, stageNodeIndex, { edgeColor }, warehouseNodeIndex);
      }

      for (const sourceStage of requestedOrigin?.sources?.stages || []) {
        const sourceStageNodeIndex = stageIndexer.index(stageByName[sourceStage]);

        if (!mergeEdges) {
          graph.setEdge(sourceStageNodeIndex, stageNodeIndex, { edgeColor }, warehouseNodeIndex);
          continue;
        }

        // One unnamed edge between the two Stages, recording every Warehouse
        // whose freight passes along it. It keeps a lone Warehouse's color;
        // shared by several, it takes none of theirs.
        const merged = graph.edge(sourceStageNodeIndex, stageNodeIndex);
        const warehouseNames: string[] = merged?.warehouseNames || [];

        if (!warehouseNames.includes(warehouseName)) {
          warehouseNames.push(warehouseName);
        }

        graph.setEdge(sourceStageNodeIndex, stageNodeIndex, {
          edgeColor: warehouseNames.length === 1 ? edgeColor : undefined,
          warehouseNames
        });
      }
    }
  }

  return { graph, stageByName, maxStageHeight };
};
