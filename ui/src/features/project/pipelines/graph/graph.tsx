import { faMap } from '@fortawesome/free-solid-svg-icons';
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome';
import {
  ControlButton,
  Controls,
  MiniMap,
  ReactFlow,
  ReactFlowInstance,
  useNodesState
} from '@xyflow/react';
import { useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';

import { ColorContext } from '@ui/context/colors';
import { RepoSubscription, WarehouseExpanded } from '@ui/extend/types';
import {
  ControllerStatus,
  getControllerStatus
} from '@ui/features/common/controller-status/controller-status';
import { useTheme } from '@ui/features/common/theme/use-theme';
import { queryCache } from '@ui/features/utils/cache';
import { Stage } from '@ui/gen/api/v2/models';

import { useDictionaryContext } from '../context/dictionary-context';
import { useFreightTimelineControllerContext } from '../context/freight-timeline-controller-context';
import { GraphContext } from '../context/graph-context';
import { StackedNodes } from '../nodes/stacked-nodes';
import warehouseStyles from '../nodes/warehouse-node.module.less';
import {
  getWarehouseState,
  isSubscriptionFailing,
  keepFailureThroughRetry,
  WarehouseState
} from '../nodes/warehouse-state';

import { CustomRepoSubscriptionNode, CustomStageNode, CustomWarehouseNode } from './custom-node';
import { edgeCarriesWarehouse, opaqueEdgeStyle } from './edge-style';
import { getLayoutKey, getMergeEdges, getMixingStages } from './layout-graph';
import { repoSubscriptionIndexer, stageIndexer, warehouseIndexer } from './node-indexer';
import { nodesOnlyIntoStacks } from './stack-nodes';
import { useEventsWatcher } from './use-events-watcher';
import { useFadingWarehouse } from './use-fading-warehouse';
import { useHeldDiscovering } from './use-held-discovering';
import {
  EDGE_FADE_MS,
  NEUTRAL_EDGE_COLOR,
  reactFlowNodeConstants,
  useReactFlowPipelineGraph
} from './use-pipeline-graph';
import { useStageSearch } from './use-stage-search';
import { ViewportControls } from './viewport-controls';

type GraphProps = {
  warehouses: WarehouseExpanded[];
  stages: Stage[];
  project: string;
  // height of the freight timeline floating over the top of the graph
  topInset?: number;
};

const nodeTypes = {
  [reactFlowNodeConstants.STACKED_NODE]: StackedNodes,
  [reactFlowNodeConstants.CUSTOM_WAREHOUSE_NODE]: CustomWarehouseNode,
  [reactFlowNodeConstants.CUSTOM_STAGE_NODE]: CustomStageNode,
  [reactFlowNodeConstants.CUSTOM_REPO_SUBSCRIPTION_NODE]: CustomRepoSubscriptionNode
};

// Keep fitted nodes clear of the freight timeline, filters and buttons
// floating over the top of the graph. The canvas runs as far past the bottom
// edge as the timeline covers at the top (see below), so the bottom padding
// takes that in too. Horizontal padding matches React Flow's default.
const getFitViewPadding = (topInset: number) =>
  ({ top: `${80 + topInset}px`, bottom: `${40 + topInset}px`, x: 0.1 }) as const;

export const Graph = (props: GraphProps) => {
  const { isDark } = useTheme();
  const reactFlowInstance = useRef<ReactFlowInstance | null>(null);
  const filterContext = useFreightTimelineControllerContext();
  const topInset = props.topInset || 0;
  const fitViewPadding = useMemo(() => getFitViewPadding(topInset), [topInset]);

  const stackedNodesParents = filterContext?.preferredFilter?.stackedNodesParents || [];

  const setStackedNodesParents = (nodes: string[]) =>
    filterContext?.setPreferredFilter({
      ...filterContext?.preferredFilter,
      stackedNodesParents: nodes
    });

  const onStack = (parentNode: string) => {
    if (!stackedNodesParents.includes(parentNode)) {
      setStackedNodesParents([...stackedNodesParents, parentNode]);
    }
  };

  const onUnstack = (parentNode: string) => {
    setStackedNodesParents(stackedNodesParents.filter((node) => node !== parentNode));
  };

  const [redraw, setRedraw] = useState(false);

  // Cheap placeholders on first paint; swap to real components on the next tick.
  // ReactFlow mounts every node at least once for measurement, so this avoids
  // paying the cost of rendering full node bodies for items that may end up
  // off-screen and culled by onlyRenderVisibleElements.
  const [ready, setReady] = useState(false);
  useEffect(() => {
    const timer = setTimeout(() => setReady(true), 10);
    return () => clearTimeout(timer);
  }, []);

  const hideSubscriptions = filterContext?.preferredFilter?.showSubscriptions === false;
  const mergeEdges = getMergeEdges(filterContext?.preferredFilter?.mergeEdges, props.stages);

  const graph = useReactFlowPipelineGraph(
    props.stages,
    props.warehouses,
    filterContext?.preferredFilter.warehouses || [],
    redraw,
    {
      afterNodes: stackedNodesParents
    },
    hideSubscriptions,
    mergeEdges
  );

  const [nodes, setNodes, onNodesChange] = useNodesState(graph.nodes);

  // useLayoutEffect fires synchronously after DOM mutations but before the browser
  // paints. This prevents the one-frame intermediate state where node content has
  // changed (and grown) but positions haven't been recalculated yet.
  useLayoutEffect(() => {
    setNodes(graph.nodes);
  }, [graph.nodes]);

  // The graph is laid out again only when what the layout is built from
  // changes, e.g. a Stage or Warehouse is added or deleted, or a Stage's
  // sources are edited. Any other change the watch events bring is taken into
  // the nodes where they are, below. Laying out replaces every node, which has
  // React Flow measure each one again, and a watch event landing in between
  // can leave a node without its edges or hidden.
  const layoutKey = useMemo(
    () => getLayoutKey(props.stages, props.warehouses),
    [props.stages, props.warehouses]
  );
  const laidOutKey = useRef(layoutKey);
  useEffect(() => {
    if (laidOutKey.current !== layoutKey) {
      laidOutKey.current = layoutKey;
      setRedraw((prev) => !prev);
    }
  }, [layoutKey]);

  useEventsWatcher(
    props.project,
    {
      onStages(stages) {
        const stageByIndex = new Map(stages.map((stage) => [stageIndexer.index(stage), stage]));
        setNodes((nodes) =>
          nodes.map((node) => {
            const stage = stageByIndex.get(node.id);
            if (stage && node.type === reactFlowNodeConstants.CUSTOM_STAGE_NODE) {
              return {
                ...node,
                data: {
                  ...node.data,
                  value: stage
                }
              };
            }

            return node;
          })
        );

        for (const stage of stages) {
          queryCache.imageStageMatrix.update(stage);
        }
      },
      onWarehouses(warehouses) {
        const warehouseByIndex = new Map(
          warehouses.map((warehouse) => [warehouseIndexer.index(warehouse), warehouse])
        );
        setNodes((nodes) =>
          nodes.map((node) => {
            const warehouse = warehouseByIndex.get(node.id);
            if (warehouse && node.type === reactFlowNodeConstants.CUSTOM_WAREHOUSE_NODE) {
              return {
                ...node,
                data: {
                  ...node.data,
                  value: warehouse
                }
              };
            }

            return node;
          })
        );

        queryCache.freight.refetch(props.project);
      }
    },
    filterContext?.preferredFilter?.warehouses || []
  );

  // the Warehouses as last shown, which a failed one's retries leave in place
  const shownWarehouses = useRef<Record<string, WarehouseExpanded>>({});

  const warehouseByName = useMemo(() => {
    const warehouseByName: Record<string, WarehouseExpanded> = {};

    for (const warehouse of props.warehouses) {
      const name = warehouse.metadata?.name || '';
      warehouseByName[name] = keepFailureThroughRetry(shownWarehouses.current[name], warehouse);
    }

    return warehouseByName;
  }, [props.warehouses]);

  // Recorded once committed, so that a render React discards never becomes
  // what the next one compares against.
  useLayoutEffect(() => {
    shownWarehouses.current = warehouseByName;
  }, [warehouseByName]);

  const dictionaryContext = useDictionaryContext();
  const heartbeatsByController = dictionaryContext?.heartbeatsByController;
  const defaultControllerName = dictionaryContext?.defaultControllerName;

  // The controller responsible for each Warehouse, and the state the
  // Warehouse is in given it: a Warehouse with no controller has failed,
  // whatever discovery, refresh or failure it last reported.
  const controllerByWarehouse = useMemo(() => {
    const controllers: Record<string, ControllerStatus> = {};

    for (const [name, warehouse] of Object.entries(warehouseByName)) {
      controllers[name] = getControllerStatus(
        warehouse?.spec?.shard,
        heartbeatsByController,
        defaultControllerName
      );
    }

    return controllers;
  }, [warehouseByName, heartbeatsByController, defaultControllerName]);

  const stateByWarehouse = useMemo(() => {
    const states: Record<string, WarehouseState> = {};

    for (const [name, warehouse] of Object.entries(warehouseByName)) {
      states[name] = getWarehouseState(warehouse, controllerByWarehouse[name]);
    }

    return states;
  }, [warehouseByName, controllerByWarehouse]);

  const discoveringNow = useMemo(
    () =>
      Object.keys(stateByWarehouse).filter(
        (name) => stateByWarehouse[name].phase === 'discovering'
      ),
    [stateByWarehouse]
  );

  // held a moment past a quick discovery, so that its loader and edge
  // animation do not blink
  const heldDiscovering = useHeldDiscovering(discoveringNow);

  // The hold outlasts a discovery, not the controller: a Warehouse whose
  // controller is gone stops discovering at once.
  const discoveringWarehouses = useMemo(
    () =>
      new Set(
        [...heldDiscovering].filter((name) => !controllerByWarehouse[name]?.isControllerDead)
      ),
    [heldDiscovering, controllerByWarehouse]
  );

  const [hoveredWarehouseName, setHoveredWarehouseName] = useState<string | null>(null);
  const fadingWarehouseName = useFadingWarehouse(hoveredWarehouseName, EDGE_FADE_MS);
  const { warehouseColorMap } = useContext(ColorContext);

  const edgeType = filterContext?.preferredFilter?.stepEdges ? 'step' : 'default';

  // Stages whose edges all lead into stacks offer no stacking of their own:
  // there is nothing after them left to stack.
  const onlyIntoStacks = useMemo(() => nodesOnlyIntoStacks(graph.edges), [graph.edges]);

  // Step edges into a Stage that takes freight from more than one Warehouse
  // take none of their Warehouses' colors.
  const typedEdges = useMemo(() => {
    const mixingStages = getMixingStages(props.stages);

    return graph.edges.map((e) => {
      if (edgeType === 'step' && mixingStages.has(e.target)) {
        return { ...e, type: edgeType, style: { ...e.style, stroke: NEUTRAL_EDGE_COLOR } };
      }

      return e.type === edgeType ? e : { ...e, type: edgeType };
    });
  }, [graph.edges, edgeType, props.stages]);

  // The layout is throttled and does not rerun as Warehouses change, so the
  // edges into a Warehouse are drawn by its state here, from the live
  // Warehouse, rather than baked in with the layout.
  const discoveryEdges = useMemo(() => {
    return typedEdges.map((edge) => {
      const warehouseName = edge.data?.subscriptionWarehouse as string | undefined;
      const subscription = edge.data?.subscription as RepoSubscription | undefined;

      if (!warehouseName || !subscription) {
        return edge;
      }

      const state = stateByWarehouse[warehouseName] ?? getWarehouseState(undefined);

      if (discoveringWarehouses.has(warehouseName)) {
        return {
          ...edge,
          className: warehouseStyles.edgeDiscovering,
          style: { ...edge.style, stroke: 'var(--kargo-color-info)', strokeOpacity: 0.7 }
        };
      }

      if (isSubscriptionFailing(state, subscription)) {
        return {
          ...edge,
          className: warehouseStyles.edgeFailing,
          style: { ...edge.style, stroke: 'var(--kargo-color-error)', strokeOpacity: 0.6 }
        };
      }

      return edge;
    });
  }, [typedEdges, stateByWarehouse, discoveringWarehouses]);

  const edges = useMemo(() => {
    // A project with a single Warehouse has nothing to pick out, and no
    // Warehouse colors either. One with more is highlighted even when the
    // Warehouse filter leaves a single one drawn.
    if ((!hoveredWarehouseName && !fadingWarehouseName) || props.warehouses.length < 2) {
      return discoveryEdges;
    }

    // Highlight edges carrying the hovered warehouse's freight and dim all others.
    // zIndex is used to ensure that the highlighted edges are drawn on top of the dimmed edges.
    // The edges of the warehouse last hovered stay above the dimmed ones while
    // they fade back, rather than drop under the edges they cross at once.
    // No edge goes above 0: nodes are at 0 and come after the edges, so they
    // stay drawn over every edge, highlighted or not.
    // They take the hovered warehouse's color, so that the edges drawn without
    // it, merged edges shared with other warehouses and step edges, show it too.
    const hoveredColor = hoveredWarehouseName && warehouseColorMap?.[hoveredWarehouseName];

    return discoveryEdges.map((edge) => {
      if (!hoveredWarehouseName || !edgeCarriesWarehouse(edge, hoveredWarehouseName)) {
        const fading = !!fadingWarehouseName && edgeCarriesWarehouse(edge, fadingWarehouseName);
        return { ...edge, zIndex: fading ? -1 : -2 };
      }
      const color = hoveredColor || (edge.style?.stroke as string) || '#000';
      return {
        ...edge,
        zIndex: 0,
        style: {
          ...edge.style,
          stroke: color,
          strokeOpacity: 0.6,
          filter: `drop-shadow(0 0 7px ${color}50)`
        }
      };
    });
  }, [
    discoveryEdges,
    hoveredWarehouseName,
    fadingWarehouseName,
    props.warehouses.length,
    warehouseColorMap
  ]);

  // Step edges are drawn opaque, in the color each shows see-through, whatever
  // state they are drawn in. This comes last, after every state that sets an
  // opacity, such as a hovered Warehouse's.
  const shownEdges = useMemo(
    () =>
      edgeType === 'step'
        ? edges.map((edge) => ({ ...edge, style: opaqueEdgeStyle(edge.style) }))
        : edges,
    [edges, edgeType]
  );

  // Fitting leaves out the subscriptions when there are too many of them.
  const fitNodeIds = useMemo(() => {
    const subscriptionNodes = nodes.filter((n) => repoSubscriptionIndexer.is(n.id));

    if (subscriptionNodes.length > 8) {
      return nodes.filter((n) => !repoSubscriptionIndexer.is(n.id)).map((n) => n.id);
    }

    return undefined;
  }, [nodes]);

  // React Flow hands these to a fit it has queued but not yet run, such as the
  // fit button's, each time they change. The button's redraw lays the graph out
  // anew, so they are kept the same while the same nodes are fitted, or the
  // button's fit would lose its duration and jump.
  const fitNodesKey = fitNodeIds?.join(',');
  const fitViewOptions = useMemo(
    () => ({ nodes: fitNodeIds?.map((id) => ({ id })), padding: fitViewPadding }),
    [fitNodesKey, fitViewPadding]
  );

  // Showing or hiding subscriptions moves every node, so the view is fitted
  // again. Running on the new layout only gets the fit close: React Flow does
  // not hold the new nodes yet. What lands it on them is that React Flow
  // queues a fit until its nodes are measured, which the new ones are not
  // until they render. Moving the view directly here, e.g. with setViewport,
  // would fit the layout they replace.
  const fittedHideSubscriptions = useRef(hideSubscriptions);
  useEffect(() => {
    if (fittedHideSubscriptions.current === hideSubscriptions) {
      return;
    }
    fittedHideSubscriptions.current = hideSubscriptions;
    reactFlowInstance.current?.fitView({ padding: fitViewPadding });
  }, [graph.nodes]);

  const stageSearchQuery = useStageSearch({
    search: filterContext?.stageSearch || '',
    stages: props.stages,
    nodes,
    overviewFitOptions: fitViewOptions,
    reactFlowInstance,
    fitViewPadding
  });

  const loggedRef = useRef(false);
  const mountTimeRef = useRef(performance.now());
  useEffect(() => {
    if (loggedRef.current || graph.nodes.length === 0) {
      return;
    }
    loggedRef.current = true;
    requestAnimationFrame(() => {
      // eslint-disable-next-line no-console
      console.log(
        `[Graph] painted in ${((performance.now() - mountTimeRef.current) / 1000).toFixed(3)}s`
      );
    });
  }, [graph.nodes]);

  return (
    <GraphContext.Provider
      value={{
        warehouseByName,
        discoveringWarehouses,
        stackedNodesParents,
        onStack,
        onUnstack,
        onlyIntoStacks,
        ready,
        hoveredWarehouseName,
        setHoveredWarehouseName,
        stageSearchQuery
      }}
    >
      {/* React Flow centers the graph on its canvas, which runs under the
          freight timeline. Running it as far past the bottom edge, where it
          is cut off, puts the canvas's middle in the middle of what is in
          view, so fitting and zooming center there. The graph clips the
          part past the edge itself, so that the page around it still
          scrolls, e.g. to a tall images panel. Clip rather than hide: a
          hidden overflow still scrolls to show a focused element, such as a
          node in the part cut off. */}
      <div className='h-full overflow-clip'>
        {/* React Flow overrides a height set on itself, so it fills this. */}
        <div style={{ height: `calc(100% + ${topInset}px)` }}>
          <ReactFlow
            className='kargo-pipeline-graph'
            colorMode={isDark ? 'dark' : 'light'}
            nodes={nodes}
            // Sizes only, so that a node replaced by a watch event keeps them.
            // Without them React Flow drops the node's handles, and its edges are
            // drawn afresh, restarting their animation.
            onNodesChange={(changes) =>
              onNodesChange(changes.filter((c) => c.type === 'dimensions'))
            }
            edges={shownEdges}
            nodeTypes={nodeTypes}
            fitView
            fitViewOptions={fitViewOptions}
            proOptions={{ hideAttribution: true }}
            minZoom={nodes.length > 100 ? 0.4 : 0.2}
            maxZoom={1.4}
            onlyRenderVisibleElements
            panOnDrag
            onInit={(inst) => (reactFlowInstance.current = inst)}
          >
            {filterContext?.preferredFilter?.showMinimap && (
              <MiniMap
                style={{
                  width: 140,
                  height: 100,
                  background: 'var(--kargo-color-bg-container, white)',
                  border: '1px solid var(--kargo-color-border, lightblue)',
                  borderRadius: '5px',
                  // above the part of the canvas past the bottom edge
                  bottom: topInset
                }}
                pannable
              />
            )}
            <Controls
              // above the part of the canvas past the bottom edge
              style={{ bottom: topInset }}
              // ViewportControls stands in for these, animated
              showZoom={false}
              showFitView={false}
              showInteractive={false}
            >
              <ViewportControls
                fitViewOptions={fitViewOptions}
                onFitView={() => setRedraw((prev) => !prev)}
              />
              <ControlButton
                title={
                  filterContext?.preferredFilter?.showMinimap ? 'Hide Minimap' : 'Show Minimap'
                }
                onClick={() =>
                  filterContext?.setPreferredFilter({
                    ...filterContext?.preferredFilter,
                    showMinimap: !filterContext?.preferredFilter?.showMinimap
                  })
                }
              >
                <FontAwesomeIcon icon={faMap} />
              </ControlButton>
            </Controls>
          </ReactFlow>
        </div>
      </div>
    </GraphContext.Provider>
  );
};
