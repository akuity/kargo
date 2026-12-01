import { ColumnType } from 'antd/es/table';

import { isStageControlFlow } from '@ui/features/project/pipelines/nodes/stage-meta-utils';
import { StageNodeHealth } from '@ui/features/project/pipelines/nodes/stage-node-health';
import { Stage } from '@ui/gen/api/v2/models';

// The Stage's health as its node in the graph states it. A control flow
// Stage's node states none, so neither does its row.
export const healthColumn = (): ColumnType<Stage> => ({
  title: 'Health',
  width: '10%',
  render: (_, stage) => (isStageControlFlow(stage) ? '-' : <StageNodeHealth stage={stage} />)
});
