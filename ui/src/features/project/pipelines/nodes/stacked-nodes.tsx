import { Handle, Position } from '@xyflow/react';
import { Button, Card, Typography } from 'antd';
import classNames from 'classnames';
import { Fragment } from 'react';

import { getControllerStatus } from '@ui/features/common/controller-status/controller-status';
import { useToneColor } from '@ui/features/common/status-tone';
import { Stage } from '@ui/gen/api/v2/models';

import { useDictionaryContext } from '../context/dictionary-context';
import { useGraphContext } from '../context/graph-context';
import { stackSizer } from '../graph/node-sizer';

import styles from './node-size-source-of-truth.module.less';
import { summarizeHealth, summarizeStatus, SummaryPart } from './stack-summary';

// What is well is stated quietly; what wants a look is stated in its color.
const PartCount = (props: { part: SummaryPart }) => {
  const color = useToneColor(props.part.tone);
  const quiet = props.part.tone === 'success' || props.part.tone === 'muted';

  return (
    <span style={quiet ? undefined : { color }}>
      {props.part.count} {props.part.label}
    </span>
  );
};

const PartBar = (props: { part: SummaryPart }) => {
  const color = useToneColor(props.part.tone);

  return (
    <div className='rounded-full' style={{ flexGrow: props.part.count, backgroundColor: color }} />
  );
};

// SummaryRow states how a stack's Stages stand on one count, in words and as
// a bar split in proportion. Too many counts to fit are cut short, and stated
// whole on hover.
const SummaryRow = (props: { label: string; parts: SummaryPart[] }) => (
  <div className='mt-2.5'>
    <div className='flex justify-between gap-2 text-xs'>
      <span className='shrink-0' style={{ color: 'var(--kargo-color-text-tertiary, #8c8c8c)' }}>
        {props.label}
      </span>
      <span
        className='min-w-0 truncate text-right'
        style={{ color: 'var(--kargo-color-text-secondary, #595959)' }}
        title={props.parts.map((part) => `${part.count} ${part.label}`).join(' · ')}
      >
        {props.parts.map((part, i) => (
          <Fragment key={part.label}>
            {i > 0 && ' · '}
            <PartCount part={part} />
          </Fragment>
        ))}
      </span>
    </div>
    <div className='flex gap-[3px] h-[3px] mt-1'>
      {props.parts.map((part) => (
        <PartBar key={part.label} part={part} />
      ))}
    </div>
  </div>
);

// the layer of the stack behind its card, showing at its right and bottom
// edges. It is drawn as the card in front of it and the Stages are, in a
// container's color and outlined as AntD outlines its cards.
const StackLayer = () => (
  <div
    className='absolute w-full h-full top-1.5 left-1.5 z-10 rounded-[10px]'
    style={{
      background: 'var(--kargo-color-bg-container)',
      border: '1px solid var(--kargo-color-border-secondary)'
    }}
  />
);

export const StackedNodeBody = (props: {
  id?: string;
  count?: number;
  status?: SummaryPart[];
  health?: SummaryPart[];
  onClick?: () => void;
}) => (
  <div
    id={props.id}
    className={classNames(styles['stacked-node-size'], 'relative nodrag cursor-default')}
  >
    <StackLayer />
    <Card
      className={classNames(styles['stacked-node-size'], 'relative z-20')}
      style={{ borderRadius: 10 }}
      styles={{ body: { padding: 12 } }}
    >
      <div className='flex items-center justify-between'>
        <Typography.Text strong>
          {props.count !== undefined
            ? `${props.count} stage${props.count === 1 ? '' : 's'}`
            : 'Stages'}
        </Typography.Text>
        <Button onClick={props.onClick}>Expand</Button>
      </div>
      {!!props.status?.length && <SummaryRow label='Status' parts={props.status} />}
      {!!props.health?.length && <SummaryRow label='Health' parts={props.health} />}
    </Card>
  </div>
);

export const StackedNodes = (props: {
  data: {
    // x stages
    value: number;
    id: string;
    parentNodeId: string;
    // the Stages stacked
    stageNames?: string[];
  };
}) => {
  const graphContext = useGraphContext();
  const dictionaryContext = useDictionaryContext();

  // The node is placed as though it were this tall, so the card is centered
  // in that height, as the other nodes are in theirs. Otherwise its handle
  // sits above the middle the edges into it are laid out to meet.
  const height = stackSizer.size().height;

  // the live Stages, which a watch keeps current between layouts
  const stages = (props.data?.stageNames || [])
    .map((name) => dictionaryContext?.stageByName?.[name])
    .filter((stage): stage is Stage => !!stage);

  // as each Stage's own node decides it: a Stage whose controller is gone has
  // failed, whatever its conditions last said
  const status = summarizeStatus(
    stages,
    (stage) =>
      getControllerStatus(
        stage.spec?.shard,
        dictionaryContext?.heartbeatsByController,
        dictionaryContext?.defaultControllerName
      ).isControllerDead
  );

  return (
    <>
      <Handle position={Position.Left} type='target' style={{ top: '50%' }} />
      <div className='flex items-center' style={{ height }}>
        <StackedNodeBody
          count={props.data?.stageNames?.length ?? props.data?.value}
          status={status}
          health={summarizeHealth(stages)}
          onClick={() => graphContext?.onUnstack(props.data.parentNodeId)}
        />
      </div>
    </>
  );
};
