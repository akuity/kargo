import { layout } from '@dagrejs/dagre';
import { Edge, MarkerType, Node } from '@xyflow/react';
import { useContext, useEffect, useLayoutEffect, useRef, useState } from 'react';

import { ColorContext } from '@ui/context/colors';
import { WarehouseExpanded } from '@ui/extend/types';
import { Stage } from '@ui/gen/api/v2/models';

import { edgeIndexer } from './edge-indexer';
import { layoutGraph } from './layout-graph';
import { stackedIndexer, warehouseIndexer } from './node-indexer';
import { repoSubscriptionSizer, stackSizer, stageSizer, warehouseSizer } from './node-sizer';
import { stackNodes } from './stack-nodes';

// Dagre spaces every rank alike, which leaves a subscription as far from its
// Warehouse as one Stage is from the next. A subscription connects to nothing
// but its Warehouse, so after layout it is moved in to sit this far short of
// the Warehouse's left edge. It is placed from the Warehouse rather than
// shifted by a fixed amount because it does not always sit in the first rank:
// a Warehouse that feeds only a Stage further down is ranked just ahead of
// that Stage, and its subscriptions just ahead of it, among other Stages.
const subscriptionGap = 100;

export const reactFlowNodeConstants = {
  STACKED_NODE: 'stacked-node',
  CUSTOM_WAREHOUSE_NODE: 'custom-warehouse-node',
  CUSTOM_REPO_SUBSCRIPTION_NODE: 'custom-repo-subscription-node',
  CUSTOM_STAGE_NODE: 'custom-stage-node'
};

// the color of an edge that takes none of a Warehouse's
export const NEUTRAL_EDGE_COLOR = '#9ca3af';

// how long an edge takes to fade in or out of a hovered Warehouse's highlight
export const EDGE_FADE_MS = 500;

export const useReactFlowPipelineGraph = (
  stages: Stage[],
  warehouses: WarehouseExpanded[],
  // basically list of warehouses
  pipeline: string[],
  redraw: boolean,
  stack?: {
    afterNodes?: string[];
  },
  hideSubscriptions?: boolean,
  mergeEdges?: boolean
) => {
  const { warehouseColorMap } = useContext(ColorContext);

  // The Stages and Warehouses as last rendered. A layout held back by the
  // throttle below lays these out, not those it was scheduled with: the graph
  // takes in watch events without laying out again, so those can be seconds
  // out of date, and laying them out would undo what it took in.
  const latest = useRef({ stages, warehouses });
  useLayoutEffect(() => {
    latest.current = { stages, warehouses };
  }, [stages, warehouses]);

  const [result, setResult] = useState<{ nodes: Node[]; edges: Edge[] }>({
    nodes: [],
    edges: []
  });
  const lastRunRef = useRef(0);
  const functionCalled = useRef(false);
  // the Stages stacked, by name, as the array is rebuilt whenever the URL
  // changes, even when they do not
  const stacked = (stack?.afterNodes || []).join(',');
  // Likewise the Warehouses filtered in, and the Warehouses' colors, whose map
  // is rebuilt on every Warehouse update, with the same colors. Laid out again
  // on a new array or map, the graph would be laid out on every such update.
  const filtered = pipeline.join(',');
  const colors = JSON.stringify(warehouseColorMap ?? {});
  // the display settings the current layout was computed with
  const laidOut = useRef({ hideSubscriptions, mergeEdges, stacked });

  useEffect(() => {
    const compute = () => {
      lastRunRef.current = Date.now();
      laidOut.current = { hideSubscriptions, mergeEdges, stacked };

      // eslint-disable-next-line prefer-const
      let { graph, stageByName, maxStageHeight } = layoutGraph(
        {
          stages: latest.current.stages,
          ignore(s) {
            return (
              !!pipeline.length &&
              !s.spec?.requestedFreight?.find((f) => pipeline.includes(f?.origin?.name || ''))
            );
          }
        },
        {
          warehouses: latest.current.warehouses,
          ignore(w) {
            return !!pipeline.length && !pipeline.includes(w?.metadata?.name || '');
          }
        },
        warehouseColorMap,
        hideSubscriptions,
        mergeEdges
      );

      // Laid out whole, before any Stages are stacked away, so that stacking or
      // expanding them leaves every other node where it is. Laid out without
      // them, dagre would pack the rest anew, e.g. close up a column it had
      // spread out to line up with a taller one now stacked.
      layout(graph, { disableOptimalOrderHeuristic: true });

      graph = stackNodes(stack?.afterNodes || [], graph, stageByName, maxStageHeight);

      const reactFlowNodes: Node[] = [];
      const reactFlowEdges: Edge[] = [];

      // y-coordinate of each warehouse after layout. Stage nodes use this to
      // sort their per-warehouse handles top-to-bottom so edges enter in the
      // same vertical order as the source warehouses, avoiding crossings.
      const warehouseY: Record<string, number> = {};
      for (const node of graph.nodes()) {
        const dagreNode = graph.node(node);
        if (dagreNode?.warehouse) {
          warehouseY[dagreNode.warehouse?.metadata?.name || ''] = dagreNode.y;
        }
      }

      for (const node of graph.nodes()) {
        const dagreNode = graph.node(node);

        if (stackedIndexer.is(node)) {
          const stackedActualHeight = stackSizer.size().height;
          reactFlowNodes.push({
            id: node,
            type: reactFlowNodeConstants.STACKED_NODE,
            position: {
              x: dagreNode?.x - dagreNode?.width / 2,
              y: dagreNode?.y - stackedActualHeight / 2
            },
            data: {
              value: dagreNode?.value,
              id: dagreNode?.id,
              parentNodeId: dagreNode?.parentNodeId,
              stageNames: dagreNode?.stageNames
            }
          });
          continue;
        }

        let actualHeight: number;
        let customGraphType: string;
        if (dagreNode?.warehouse) {
          customGraphType = reactFlowNodeConstants.CUSTOM_WAREHOUSE_NODE;
          actualHeight = warehouseSizer.size().height;
        } else if (dagreNode?.subscription) {
          customGraphType = reactFlowNodeConstants.CUSTOM_REPO_SUBSCRIPTION_NODE;
          actualHeight = repoSubscriptionSizer.size().height;
        } else {
          customGraphType = reactFlowNodeConstants.CUSTOM_STAGE_NODE;
          actualHeight = stageSizer.size().height;
        }

        let x = dagreNode?.x - dagreNode?.width / 2;

        const parent =
          dagreNode?.subscriptionParent &&
          graph.node(warehouseIndexer.index(dagreNode.subscriptionParent));

        // only ever moved in towards the Warehouse, never out past dagre
        if (parent) {
          const warehouseLeft = parent.x - parent.width / 2;
          x = Math.max(x, warehouseLeft - subscriptionGap - dagreNode.width);
        }

        reactFlowNodes.push({
          id: node,
          type: customGraphType,
          position: {
            x,
            y: dagreNode?.y - actualHeight / 2
          },
          data: {
            label: node,
            value: dagreNode?.warehouse || dagreNode?.subscription || dagreNode?.stage,
            subscriptionParent: dagreNode?.subscriptionParent,
            warehouseY,
            mergeEdges
          }
        });
      }

      for (const edge of graph.edges()) {
        const belongsToWarehouse = warehouseIndexer.getWarehouseName(edge.name || '');

        const dagreEdge = graph.edge(edge);

        reactFlowEdges.push({
          id: edgeIndexer.index(belongsToWarehouse, edge.v, edge.w),
          source: edge.v,
          target: edge.w,
          animated: false,
          type: 'default',
          sourceHandle: belongsToWarehouse,
          targetHandle: belongsToWarehouse,
          data: {
            warehouseName: belongsToWarehouse,
            // every Warehouse whose freight a merged edge between two Stages
            // carries
            warehouseNames: dagreEdge.warehouseNames,
            subscription: dagreEdge.subscription,
            subscriptionWarehouse: dagreEdge.subscriptionWarehouse
          },
          // the arrow scales with the edge's stroke, so a subscription's thinner
          // edge is given a larger one, outlined more lightly
          markerEnd: {
            type: MarkerType.ArrowClosed,
            color: '#777',
            width: dagreEdge.subscription ? 10 : 6,
            height: dagreEdge.subscription ? 10 : 6,
            strokeWidth: dagreEdge.subscription ? 1 : 2
          },
          style: {
            // a subscription only feeds its Warehouse, so its edge is drawn
            // thinner than the edges Freight travels along
            strokeWidth: dagreEdge.subscription ? 2 : 4,
            stroke: dagreEdge.edgeColor || NEUTRAL_EDGE_COLOR,
            strokeOpacity: 0.3,
            // stroke too, as step edges are highlighted by their color, being
            // drawn opaque
            transition: `d 0.3s ease, stroke ${EDGE_FADE_MS}ms ease, stroke-opacity ${EDGE_FADE_MS}ms ease, filter 0.2s ease`
          }
        });
      }

      setResult({ nodes: reactFlowNodes, edges: reactFlowEdges });
    };

    // Run the first layout immediately so the graph paints without delay, and
    // likewise one that changes a display setting, such as showing or hiding
    // subscriptions, or stacking or expanding Stages, which the user has just
    // asked for and is waiting on.
    // Subsequent recomputes are throttled to at most once per 3s, since layout
    // is expensive and watch-driven redraws can fire frequently. The watch
    // hooks coalesce their event bursts (see watch-utils debounce), which keeps
    // this throttle from being starved by a constant stream of redraw triggers.
    const displayChanged =
      laidOut.current.hideSubscriptions !== hideSubscriptions ||
      laidOut.current.mergeEdges !== mergeEdges ||
      laidOut.current.stacked !== stacked;

    if (!functionCalled.current || displayChanged) {
      functionCalled.current = true;
      compute();
      return;
    }

    const elapsed = Date.now() - lastRunRef.current;
    const delay = Math.max(0, 3000 - elapsed);
    const id = setTimeout(compute, delay);
    return () => clearTimeout(id);
  }, [stacked, filtered, redraw, colors, hideSubscriptions, mergeEdges]);

  return result;
};
