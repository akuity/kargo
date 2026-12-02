import { createContext, useContext } from 'react';

import { Freight } from '@ui/gen/api/v2/models';

import { timerangeTypes } from '../freight/filter-timerange-utils';

export type FreightTimelineControllerContextType = {
  viewingFreight: Freight | null;
  setViewingFreight: (freight: Freight | null) => void;
  stageSearch: string;
  setStageSearch: (search: string) => void;
  preferredFilter: {
    showColors: boolean;
    showAlias: boolean;
    // whether the freight timeline's artifact tags name the Warehouse
    // subscription each artifact came from; unset until the user chooses, when
    // getShowSubscriptionNames decides
    showSubscriptionNames?: boolean;
    sources: string[]; // repoURL
    timerange: timerangeTypes;
    warehouses: string[];
    hideUnusedFreights: boolean;
    // the one Warehouse whose freight the freight timeline shows; '' for every
    // Warehouse. Unlike `warehouses`, it leaves the graph alone.
    freightTimelineWarehouse: string;
    stackedNodesParents: string[];
    // whether the graph draws each Warehouse's subscriptions
    showSubscriptions: boolean;
    // whether the graph draws one edge between two Stages for every Warehouse
    // whose freight passes along it, rather than one edge per Warehouse; unset
    // until the user chooses, when getMergeEdges decides
    mergeEdges?: boolean;
    images: boolean;
    view: 'graph' | 'list';
    showMinimap: boolean;
    stepEdges: boolean;
  };
  setPreferredFilter: (filter: FreightTimelineControllerContextType['preferredFilter']) => void;
};

export const FreightTimelineControllerContext =
  createContext<FreightTimelineControllerContextType | null>(null);

export const useFreightTimelineControllerContext = () =>
  useContext(FreightTimelineControllerContext);
