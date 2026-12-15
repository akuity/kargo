import { Handle, Position } from '@xyflow/react';
import { Skeleton } from 'antd';

import { RepoSubscription, WarehouseExpanded } from '@ui/extend/types';
import { Stage } from '@ui/gen/api/v2/models';

import { useDictionaryContext } from '../context/dictionary-context';
import { useGraphContext } from '../context/graph-context';
import { StageNode } from '../nodes/stage-node';
import { SubscriptionNode } from '../nodes/subscription-node';
import { WarehouseNode } from '../nodes/warehouse-node';

import { repoSubscriptionIndexer } from './node-indexer';
import { repoSubscriptionSizer, stageSizer, warehouseSizer } from './node-sizer';

const NodePlaceholder = ({ width, height }: { width: number; height: number }) => (
  <Skeleton.Node active style={{ width, height }} />
);

export const CustomWarehouseNode = (props: {
  data: {
    label: string;
    value: WarehouseExpanded;
    subscriptionParent?: WarehouseExpanded;
    warehouseY?: Record<string, number>;
  };
  id?: string;
}) => {
  const graphContext = useGraphContext();

  if (!props.data.value) {
    return null;
  }

  const handleId = props.data?.value?.metadata?.name || '';
  const height = warehouseSizer.size().height;

  // The Warehouse as it is now, from the list the watch keeps up to date, as
  // for Stage nodes: the node's own copy is updated only by a watch event or a
  // new layout.
  const warehouse = graphContext?.warehouseByName?.[handleId] || props.data.value;

  const WarehouseNodeBox = graphContext?.ready ? (
    <WarehouseNode warehouse={warehouse} />
  ) : (
    <NodePlaceholder {...warehouseSizer.size()} />
  );

  return (
    <>
      <Handle
        id={handleId}
        type='target'
        position={Position.Left}
        style={{
          top: '50%',
          backgroundColor: 'transparent',
          stroke: 'none',
          border: 'none',
          left: 3
        }}
      />
      <div
        id={props.id}
        className='nodrag cursor-default flex items-center'
        style={{ height }}
        onMouseEnter={() =>
          graphContext?.setHoveredWarehouseName(props.data.value?.metadata?.name || '')
        }
        onMouseLeave={() => graphContext?.setHoveredWarehouseName(null)}
      >
        {WarehouseNodeBox}
      </div>
      <Handle
        id={handleId}
        type='source'
        position={Position.Right}
        style={{
          top: '50%',
          backgroundColor: 'transparent',
          stroke: 'none',
          border: 'none',
          right: 4
        }}
      />
    </>
  );
};

export const CustomRepoSubscriptionNode = (props: {
  data: {
    label: string;
    value: RepoSubscription;
    subscriptionParent: WarehouseExpanded;
  };
  id?: string;
}) => {
  const graphContext = useGraphContext();

  if (!props.data.value) {
    return null;
  }

  const RepoSubscriptionNodeBox = graphContext?.ready ? (
    <SubscriptionNode subscription={props.data.value} />
  ) : (
    <NodePlaceholder {...repoSubscriptionSizer.size()} />
  );

  const id = repoSubscriptionIndexer.index(props.data.subscriptionParent, props.data.value);
  const height = repoSubscriptionSizer.size().height;

  return (
    <>
      <Handle
        id={id}
        type='target'
        position={Position.Left}
        style={{
          top: '50%',
          backgroundColor: 'transparent',
          stroke: 'none',
          border: 'none',
          left: 2
        }}
      />
      <div id={props.id} className='nodrag cursor-default flex items-center' style={{ height }}>
        {RepoSubscriptionNodeBox}
      </div>
      <Handle
        id={id}
        type='source'
        position={Position.Right}
        style={{
          top: '50%',
          backgroundColor: 'transparent',
          stroke: 'none',
          border: 'none',
          right: 4
        }}
      />
    </>
  );
};

export const CustomStageNode = (props: {
  data: {
    label: string;
    value: Stage;
    warehouseY?: Record<string, number>;
  };
  id?: string;
}) => {
  const graphContext = useGraphContext();
  const dictionaryContext = useDictionaryContext();

  if (!props.data.value) {
    return null;
  }

  // The Stage as it is now, from the list the watch keeps up to date. The
  // node's own copy is updated only by a watch event or a new layout, and a
  // list reloaded after the watch expired brings neither, which would leave the
  // node showing the Stage as it was. The handles below still follow the node's
  // own copy, as they have to match the edges laid out with it.
  const stage =
    dictionaryContext?.stageByName?.[props.data.value.metadata?.name || ''] ?? props.data.value;

  const StageNodeBox = graphContext?.ready ? (
    <StageNode stage={stage} />
  ) : (
    <NodePlaceholder {...stageSizer.size()} />
  );

  const height = stageSizer.size().height;

  // Sort the per-warehouse handles by the y-coordinate of their source
  // warehouse in the dagre layout. This makes the handles' top-to-bottom
  // order match the warehouses' top-to-bottom order, so edges enter the
  // stage without crossing each other.
  const sortedRequestedFreight = [...(props.data.value.spec?.requestedFreight || [])].sort(
    (a, b) => {
      const yA = props.data.warehouseY?.[a?.origin?.name || ''] ?? 0;
      const yB = props.data.warehouseY?.[b?.origin?.name || ''] ?? 0;
      return yA - yB;
    }
  );

  const handleTop = (idx: number) =>
    `calc(50% + ${-((sortedRequestedFreight.length - 1) * EDGE_GAP) / 2 + idx * EDGE_GAP}px)`;

  return (
    <>
      {sortedRequestedFreight.map((freight, idx) => (
        <Handle
          key={idx}
          id={freight?.origin?.name}
          type='target'
          position={Position.Left}
          style={{
            top: handleTop(idx),
            backgroundColor: 'transparent',
            border: 'none',
            left: 2
          }}
        />
      ))}
      <div id={props.id} className='nodrag cursor-default flex items-center' style={{ height }}>
        {StageNodeBox}
      </div>
      {sortedRequestedFreight.map((freight, idx) => (
        <Handle
          key={idx}
          id={freight?.origin?.name}
          type='source'
          position={Position.Right}
          style={{
            top: handleTop(idx),
            backgroundColor: 'transparent',
            border: 'none',
            right: 4
          }}
        />
      ))}
      <Handle
        type='source'
        position={Position.Right}
        style={{ top: '50%', backgroundColor: 'transparent', border: 'none', right: 4 }}
      />
    </>
  );
};

const EDGE_GAP = 16;
