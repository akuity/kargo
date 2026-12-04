import { Label } from '@dagrejs/dagre';

import { RepoSubscription, WarehouseExpanded } from '@ui/extend/types';
import { Stage } from '@ui/gen/api/v2/models';

export const warehouseLabelling = {
  label: (warehouse: WarehouseExpanded): Label => ({ warehouse })
};

export const repoSubscriptionLabelling = {
  label: (warehouse: WarehouseExpanded, subscription: RepoSubscription): Label => ({
    subscription,
    subscriptionParent: warehouse
  })
};

export const stageLabelling = {
  label: (stage: Stage): Label => ({ stage })
};

export const stackedLabelling = {
  label: (
    parentStage: Stage,
    parentStageId: string,
    count: number,
    stageNames: string[]
  ): Label => ({
    value: count,
    id: parentStage?.spec?.requestedFreight?.[0]?.origin?.name,
    parentNodeId: parentStageId,
    // the Stages stacked, whose status and health the stack sums up
    stageNames
  })
};
