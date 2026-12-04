import { createContext, useContext } from 'react';

import { WarehouseExpanded } from '@ui/extend/types';

export type GraphContextType = {
  warehouseByName: Record<string, WarehouseExpanded>;

  // the Warehouses to show as discovering, held a moment past a quick
  // discovery, which their loaders and subscription edges both follow
  discoveringWarehouses: Set<string>;

  // stacking
  stackedNodesParents: string[];
  onStack(parentNode: string): void;
  onUnstack(parentNode: string): void;
  // the nodes all that comes after which is stacked already, which have
  // nothing left to stack
  onlyIntoStacks: Set<string>;

  // false during the first render pass so each CustomNode renders a cheap
  // fixed-size placeholder. ReactFlow always mounts every node once -- even
  // with onlyRenderVisibleElements -- so this skips heavy node bodies on init
  // and lets the real components mount only when actually visible.
  ready: boolean;

  // name of the warehouse node currently being hovered, used to highlight
  // edges belonging to that warehouse
  hoveredWarehouseName: string | null;
  setHoveredWarehouseName(name: string | null): void;

  // the stage-search query, trimmed; each Stage marks where it occurs in its
  // name. Empty when no search is active.
  stageSearchQuery: string;
};

export const GraphContext = createContext<GraphContextType | null>(null);

export const useGraphContext = () => useContext(GraphContext);
