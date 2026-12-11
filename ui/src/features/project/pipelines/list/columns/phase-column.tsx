import { ColumnType } from 'antd/es/table';

import { Stage } from '@ui/gen/api/v2/models';

import { PhaseCell } from './phase-cell';

export const phaseColumn = (): ColumnType<Stage> => ({
  title: 'Status',
  width: '15%',
  render: (_, stage) => <PhaseCell stage={stage} />
});
