import { Button, Space, Tooltip } from 'antd';
import { ColumnType } from 'antd/es/table';

import { WarehouseExpanded } from '@ui/extend/types';
import { isStageControlFlow } from '@ui/features/project/pipelines/nodes/stage-meta-utils';
import {
  isPromotionWindowClosed,
  promotionWindowClosedMessage
} from '@ui/features/project/pipelines/promotion/promotion-window';
import { Stage } from '@ui/gen/api/v2/models';

import { ResumeAutoPromotionAction } from './resume-auto-promotion-action';
import { StageActionMenu } from './stage-action-menu';

type Props = {
  onPromote: (stage: Stage) => void;
  warehouseByName: ReadonlyMap<string, WarehouseExpanded>;
};

export const actionColumn = (props: Props): ColumnType<Stage> => ({
  align: 'right',
  // in reach however far the table is scrolled
  fixed: 'right',
  render: (_, stage) => {
    const menu = <StageActionMenu stage={stage} warehouseByName={props.warehouseByName} />;

    // nothing to promote to a control flow Stage, but its Warehouses can
    // still be refreshed
    if (isStageControlFlow(stage)) {
      return menu;
    }

    // a closed promotion window forbids promotion of this Stage
    const windowClosed = isPromotionWindowClosed(stage);

    return (
      <Space size={6}>
        <ResumeAutoPromotionAction stage={stage} />
        <Tooltip title={windowClosed ? promotionWindowClosedMessage(stage) : undefined}>
          <Button onClick={() => props.onPromote(stage)} size='small' disabled={windowClosed}>
            Promote
          </Button>
        </Tooltip>
        {menu}
      </Space>
    );
  }
});
