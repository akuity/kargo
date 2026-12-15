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
};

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
  hideSubscriptions?: Record<string, boolean>
) => {
  const graph = new graphlib.Graph<GraphMeta>({ multigraph: true });

  graph.setGraph({ rankdir: 'LR', ranksep: 150, nodesep: 60 });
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
  const maxSubscriptionHeight = 100;

  for (const w of warehouse.warehouses) {
    if (warehouse.ignore?.(w)) {
      continue;
    }

    const warehouseNodeIndex = warehouseIndexer.index(w);
    graph.setNode(warehouseNodeIndex, {
      ...warehouseLabelling.label(w),
      ...warehouseSizer.size(),
      height: maxStageHeight
    });

    if (hideSubscriptions?.[w?.metadata?.name || '']) {
      continue;
    }

    for (const s of w.spec?.subscriptions || []) {
      const subscriptionNodeIndex = repoSubscriptionIndexer.index(w, s);

      graph.setNode(subscriptionNodeIndex, {
        ...repoSubscriptionLabelling.label(w, s),
        ...repoSubscriptionSizer.size(),
        height: maxSubscriptionHeight
      });

      graph.setEdge(subscriptionNodeIndex, warehouseNodeIndex);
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
        graph.setEdge(
          stageIndexer.index(stageByName[sourceStage]),
          stageNodeIndex,
          { edgeColor },
          warehouseNodeIndex
        );
      }
    }
  }

  return { graph, stageByName, maxStageHeight };
};
