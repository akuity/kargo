import { FitViewOptions, Node, ReactFlowInstance } from '@xyflow/react';
import { RefObject, useEffect, useMemo, useRef } from 'react';

import { Stage } from '@ui/gen/api/v2/models';

import { stageIndexer } from './node-indexer';

// how long typing has to pause before the graph moves, to the matches or back
// to the whole graph, so the view does not jitter with every keystroke
const fitDelayMs = 250;
const fitDurationMs = 400;

// the padding the graph fits its nodes with, in the object form, so that the
// matches can be given more room either side of them
type FitPadding = Extract<NonNullable<FitViewOptions['padding']>, object>;

// matchStageIndices returns the node ids of the Stages whose names contain
// query, case-insensitively. An empty query matches nothing.
export const matchStageIndices = (stages: Stage[], query: string): Set<string> => {
  const matched = new Set<string>();
  const needle = query.toLowerCase();
  if (!needle) {
    return matched;
  }
  for (const stage of stages) {
    if (stage.metadata?.name?.toLowerCase().includes(needle)) {
      matched.add(stageIndexer.index(stage));
    }
  }
  return matched;
};

type StageSearchOptions = {
  // what is in the search box, as typed
  search: string;
  stages: Stage[];
  nodes: Node[];
  // how the graph is framed whole when no search is active, the same as the
  // fit button frames it
  overviewFitOptions: FitViewOptions;
  reactFlowInstance: RefObject<ReactFlowInstance | null>;
  fitViewPadding: FitPadding;
};

// useStageSearch moves the graph's view with the stage search: onto the
// Stages that match while a search is active, and back to the whole graph
// once it is cleared. It returns the query, trimmed, for the Stages to mark
// their matches with.
export const useStageSearch = ({
  search,
  stages,
  nodes,
  overviewFitOptions,
  reactFlowInstance,
  fitViewPadding
}: StageSearchOptions): string => {
  const query = search.trim();

  const matchedStageIndices = useMemo(() => matchStageIndices(stages, query), [stages, query]);

  // whether the search has moved the view onto its matches since the graph
  // was last framed whole, and so has the whole graph to give back
  const movedViewRef = useRef(false);

  useEffect(() => {
    if (matchedStageIndices.size === 0) {
      return;
    }
    const timer = setTimeout(() => {
      const nodesToFit = nodes.filter((n) => matchedStageIndices.has(n.id));
      if (nodesToFit.length > 0) {
        movedViewRef.current = true;
        reactFlowInstance.current?.fitView({
          nodes: nodesToFit,
          duration: fitDurationMs,
          padding: { ...fitViewPadding, x: 0.3 },
          maxZoom: 1
        });
      }
    }, fitDelayMs);
    return () => clearTimeout(timer);
  }, [matchedStageIndices, nodes, fitViewPadding]);

  // Back to the whole graph once the search is cleared, but only if the search
  // moved the view: one that matched nothing, or was cleared before it got to
  // move anything, leaves the view where the user put it. Waits out the same
  // pause as fitting to the matches, so clearing a query and typing another
  // straight away moves the view once rather than out and back in. Runs only
  // when the search turns on or off, so nodes changing while no search is
  // active never move the view.
  const searchActive = query !== '';
  useEffect(() => {
    if (searchActive || !movedViewRef.current) {
      return;
    }
    const timer = setTimeout(() => {
      movedViewRef.current = false;
      reactFlowInstance.current?.fitView({ ...overviewFitOptions, duration: fitDurationMs });
    }, fitDelayMs);
    return () => clearTimeout(timer);
  }, [searchActive]);

  return query;
};
