import { Button, Flex } from 'antd';
import { useContext, useState } from 'react';
import { generatePath, Link } from 'react-router-dom';

import { paths } from '@ui/config/paths';
import { ColorContext } from '@ui/context/colors';
import { WarehouseExpanded } from '@ui/extend/types';
import { WarehouseIcon } from '@ui/features/project/pipelines/warehouse-icon';
import { Stage } from '@ui/gen/api/v2/models';

import { getStageWarehouses, maxListedSources } from './stage-sources';

// The Warehouses the Stage's Freight comes from, each marked with its color
// as the graph and the freight timeline mark it, and each a way into the
// Warehouse.
export const WarehouseCell = (props: {
  stage: Stage;
  warehouseByName: ReadonlyMap<string, WarehouseExpanded>;
}) => {
  const colorContext = useContext(ColorContext);
  const [expanded, setExpanded] = useState(false);

  const names = getStageWarehouses(props.stage);

  if (!names.length) {
    return <>-</>;
  }

  // a Stage drawing from many Warehouses would otherwise stretch its row far
  // past the others
  const hiddenCount = expanded ? 0 : Math.max(names.length - maxListedSources, 0);
  const visibleNames = hiddenCount ? names.slice(0, maxListedSources) : names;

  return (
    <Flex vertical gap={4} align='flex-start'>
      {visibleNames.map((name) => {
        const warehouse = props.warehouseByName.get(name);

        // A project with a single Warehouse assigns it no color, and the tile
        // goes grey rather than borrowing one -- as does a deleted Warehouse.
        const label = (
          <>
            <WarehouseIcon color={colorContext?.warehouseColorMap?.[name]} className='flex-none' />
            <span className='truncate'>{name}</span>
          </>
        );

        // a Warehouse since deleted has nowhere to go
        if (!warehouse) {
          return (
            <Flex key={name} align='center' gap={6} className='min-w-0' title={name}>
              {label}
            </Flex>
          );
        }

        return (
          <Link
            key={name}
            to={generatePath(paths.warehouse, {
              name: warehouse.metadata?.namespace,
              warehouseName: name
            })}
            // reads as a name rather than a link, under the pointer too
            className='flex min-w-0 items-center gap-1.5 text-inherit hover:text-inherit active:text-inherit'
            title={name}
          >
            {label}
          </Link>
        );
      })}

      {names.length > maxListedSources && (
        <Button
          type='link'
          size='small'
          className='h-auto p-0 text-xs'
          onClick={() => setExpanded(!expanded)}
        >
          {expanded ? 'Show less' : `Show ${hiddenCount} more`}
        </Button>
      )}
    </Flex>
  );
};
