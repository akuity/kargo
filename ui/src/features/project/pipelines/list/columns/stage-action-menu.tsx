import { faEllipsisVertical } from '@fortawesome/free-solid-svg-icons';
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome';
import { Button, Dropdown } from 'antd';
import { ItemType, MenuItemType } from 'antd/es/menu/interface';

import { WarehouseExpanded } from '@ui/extend/types';
import { getControllerStatus } from '@ui/features/common/controller-status/controller-status';
import { useDictionaryContext } from '@ui/features/project/pipelines/context/dictionary-context';
import { getWarehouseState } from '@ui/features/project/pipelines/nodes/warehouse-state';
import { useRefreshWarehouse } from '@ui/gen/api/v2/core/core';
import { Stage } from '@ui/gen/api/v2/models';

import { getStageWarehouses } from './stage-sources';

// StageActionMenu holds what a Stage's row can do beyond promoting: for now,
// having the Warehouses its Freight comes from discover again.
export const StageActionMenu = (props: {
  stage: Stage;
  warehouseByName: ReadonlyMap<string, WarehouseExpanded>;
}) => {
  const dictionaryContext = useDictionaryContext();

  // No toast on success: the refresh shows by the item disabling itself.
  const refreshMutation = useRefreshWarehouse();

  const warehouses = getStageWarehouses(props.stage)
    .map((name) => props.warehouseByName.get(name))
    .filter((warehouse): warehouse is WarehouseExpanded => Boolean(warehouse));

  // a Warehouse since deleted has nothing to refresh
  if (!warehouses.length) {
    return null;
  }

  const refreshItems: MenuItemType[] = warehouses.map((warehouse) => {
    const name = warehouse.metadata?.name || '';

    const controller = getControllerStatus(
      warehouse.spec?.shard,
      dictionaryContext?.heartbeatsByController,
      dictionaryContext?.defaultControllerName
    );

    // Taken from the Warehouse alone, as its node in the graph takes it: the
    // refresh annotation arrives by watch a moment after the click, and the
    // item stays disabled from then until the discovery is over.
    const discovering = getWarehouseState(warehouse, controller).phase === 'discovering';

    return {
      key: `refresh-${name}`,
      label: name,
      // a refresh is only an annotation; with no controller, nothing would
      // ever act on it
      disabled: discovering || controller.isControllerDead,
      onClick: () =>
        refreshMutation.mutate({ project: warehouse.metadata?.namespace || '', warehouse: name })
    };
  });

  // More than one Warehouse folds into a submenu naming each, as the node's
  // menu folds more than one way to promote. A single one stays in place.
  const items: ItemType[] =
    refreshItems.length > 1
      ? [{ key: 'refresh', label: 'Refresh warehouse', children: refreshItems }]
      : [{ ...refreshItems[0], label: 'Refresh warehouse' }];

  return (
    <Dropdown trigger={['click']} menu={{ items }}>
      <Button
        size='small'
        type='text'
        title='Actions'
        icon={<FontAwesomeIcon icon={faEllipsisVertical} />}
      />
    </Dropdown>
  );
};
