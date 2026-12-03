import { ColumnType } from 'antd/es/table';

import { WarehouseExpanded } from '@ui/extend/types';
import { Stage } from '@ui/gen/api/v2/models';

import { WarehouseCell } from './warehouse-cell';

export const warehouseColumn = (
  warehouseByName: ReadonlyMap<string, WarehouseExpanded>
): ColumnType<Stage> => ({
  title: 'Warehouse',
  width: '15%',
  render: (_, stage) => <WarehouseCell stage={stage} warehouseByName={warehouseByName} />
});
