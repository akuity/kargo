import { faChevronDown, faUpRightAndDownLeftFromCenter } from '@fortawesome/free-solid-svg-icons';
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome';
import { Handle, Position } from '@xyflow/react';
import { Button, Card, Dropdown } from 'antd';
import classNames from 'classnames';
import { Fragment, useState } from 'react';

import { darkChromeBg } from '@ui/config/themeConfig';
import { getControllerStatus } from '@ui/features/common/controller-status/controller-status';
import { HealthStatusIcon } from '@ui/features/common/health-status/health-status-icon';
import { StageConditionIcon } from '@ui/features/common/stage-status/stage-condition-icon';
import { useStageControllerStatus } from '@ui/features/common/stage-status/use-stage-controller-status';
import { getStagePhase } from '@ui/features/common/stage-status/utils';
import { useToneColor } from '@ui/features/common/status-tone';
import { useTheme } from '@ui/features/common/theme/use-theme';
import { Stage } from '@ui/gen/api/v2/models';

import { useDictionaryContext } from '../context/dictionary-context';
import { useGraphContext } from '../context/graph-context';
import { stackSizer } from '../graph/node-sizer';

import styles from './node-size-source-of-truth.module.less';
import { summarizeHealth, summarizeStatus, SummaryPart } from './stack-summary';
import { getStageHealth, isStageControlFlow, useStageAccentColor } from './stage-meta-utils';
import { StageNode } from './stage-node';
import stageStyles from './stage-node.module.less';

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

// StackStageItem is a Stage in the menu of a stack's Stages, headed as its
// node heads it, with its color and name, and its status and health as the
// marks its node sets beside them, each saying more on hover. A mark its node
// would state as a dash is left out, its place kept so that the marks line up
// down the menu. A control flow Stage's node states neither, and says it is
// control flow instead, as the row does beside its name, greyed out.
const StackStageItem = (props: { stage: Stage }) => {
  const accentColor = useStageAccentColor(props.stage);
  const controlFlow = isStageControlFlow(props.stage);
  const { controllerName, isControllerDead } = useStageControllerStatus(props.stage);
  const phase = getStagePhase(props.stage, isControllerDead);
  const health = getStageHealth(props.stage);

  return (
    <div className='flex min-w-[200px] items-center gap-2'>
      {(controlFlow || accentColor) && (
        <span
          className={classNames(stageStyles.dot, controlFlow && stageStyles.dotMuted)}
          style={{ backgroundColor: controlFlow ? undefined : accentColor }}
        />
      )}
      <span className='truncate font-semibold'>{props.stage.metadata?.name}</span>
      {controlFlow && (
        // in capitals, as its node's own label is
        <span
          className='shrink-0 text-xs uppercase'
          style={{ color: 'var(--kargo-color-text-tertiary)' }}
        >
          Control flow
        </span>
      )}
      {!controlFlow && (
        <span className='ml-auto flex shrink-0 items-center gap-1.5 pl-4 text-[11px]'>
          <span className='flex w-3 justify-center'>
            {phase !== 'Unknown' && (
              <StageConditionIcon
                stage={props.stage}
                isControllerDead={isControllerDead}
                controllerName={controllerName}
              />
            )}
          </span>
          <span className='flex w-3 justify-center'>
            {health?.status && <HealthStatusIcon health={health} />}
          </span>
        </span>
      )}
    </div>
  );
};

export const StackedNodeBody = (props: {
  id?: string;
  count?: number;
  status?: SummaryPart[];
  health?: SummaryPart[];
  // the Stages stacked, any of which the header offers to show in the
  // stack's place
  stages?: Stage[];
  onShowStage?: (stageName: string) => void;
  onClick?: () => void;
}) => {
  const { isDark } = useTheme();

  const title =
    props.count !== undefined ? `${props.count} stage${props.count === 1 ? '' : 's'}` : 'Stages';

  return (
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
        <div className='mb-1 flex items-center justify-between'>
          <Dropdown
            trigger={['click']}
            disabled={!props.stages?.length}
            menu={{
              // outlined as the stack it opens from is, rather than on the
              // lighter, unlined surface AntD raises its menus on. On dark it
              // takes the chrome's tone, a step below the cards. Its rows run
              // edge to edge, square, so a hovered one is lit across the
              // whole menu rather than as a rounded chip inset in it.
              //
              // It scrolls past about fifteen rows. AntD lets a menu grow to
              // nearly the window's height, which, opened from a stack low on
              // the screen, runs past the window's bottom with no way to
              // scroll to what is cut off.
              style: {
                background: isDark ? darkChromeBg : 'var(--kargo-color-bg-container)',
                border: '1px solid var(--kargo-color-border-secondary)',
                borderRadius: 10,
                paddingBlock: 8,
                paddingInline: 0,
                maxHeight: 'min(480px, 60vh)',
                overflowY: 'auto'
              },
              className: '[&_.ant-dropdown-menu-item]:!rounded-none',
              items: (props.stages || []).map((stage) => ({
                key: stage.metadata?.name || '',
                label: <StackStageItem stage={stage} />
              })),
              onClick: ({ key }) => props.onShowStage?.(key)
            }}
          >
            {/* the heading names the Stages, so it opens the list of them. It
                reads as the heading it is, with no fill on hover or press. */}
            <Button
              type='text'
              size='small'
              className='-ml-[7px] font-semibold hover:!bg-transparent active:!bg-transparent'
              title='Show a Stage'
              // as the button's own icon, which AntD centers on the text. A
              // block, so that Font Awesome's nudge down onto a line of text,
              // its -0.125em vertical-align, does not leave it below center,
              // and raised to the middle of the heading's letters, which sit
              // above the middle of the line they are set on.
              icon={
                <FontAwesomeIcon
                  icon={faChevronDown}
                  className='text-[10px]'
                  style={{ display: 'block', transform: 'translateY(-1.5px)' }}
                />
              }
              iconPlacement='end'
            >
              {title}
            </Button>
          </Dropdown>
          <Button
            type='text'
            size='small'
            title={`Expand ${title}`}
            aria-label={`Expand ${title}`}
            icon={<FontAwesomeIcon icon={faUpRightAndDownLeftFromCenter} />}
            onClick={props.onClick}
          />
        </div>
        {!!props.status?.length && <SummaryRow label='Status' parts={props.status} />}
        {!!props.health?.length && <SummaryRow label='Health' parts={props.health} />}
      </Card>
    </div>
  );
};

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

  // the Stage shown in the stack's place, picked from its header. One no
  // longer stacked here, or gone, leaves the stack shown again.
  const [shownName, setShownName] = useState<string>();
  const shown = stages.find((stage) => stage.metadata?.name === shownName);

  return (
    <>
      {/* unseen, as a Stage's and a Warehouse's are: the edge's arrow says
          where it ends */}
      <Handle
        position={Position.Left}
        type='target'
        style={{ top: '50%', backgroundColor: 'transparent', border: 'none', left: 2 }}
      />
      <div className='flex items-center' style={{ height }}>
        {shown ? (
          // the Stage's own node, with the stack's layer still behind it
          <div className='relative nodrag cursor-default'>
            <StackLayer />
            <div className='relative z-20'>
              <StageNode stage={shown} onBack={() => setShownName(undefined)} />
            </div>
          </div>
        ) : (
          <StackedNodeBody
            count={props.data?.stageNames?.length ?? props.data?.value}
            status={status}
            health={summarizeHealth(stages)}
            stages={stages}
            onShowStage={setShownName}
            onClick={() => graphContext?.onUnstack(props.data.parentNodeId)}
          />
        )}
      </div>
    </>
  );
};
