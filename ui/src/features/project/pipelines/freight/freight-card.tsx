import { useDraggable } from '@dnd-kit/core';
import {
  faCheck,
  faEllipsisVertical,
  faGrip,
  faHourglass,
  faPlus,
  faTrash,
  faTriangleExclamation
} from '@fortawesome/free-solid-svg-icons';
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome';
import { Button, Dropdown, Flex, Tooltip } from 'antd';
import classNames from 'classnames';
import { Duration, formatDistance, formatDuration } from 'date-fns';
import { CSSProperties, memo, useEffect, useMemo, useRef } from 'react';
import { generatePath, useNavigate } from 'react-router-dom';

import { paths } from '@ui/config/paths';
import { RepoSubscription } from '@ui/extend/types';
import { useModal } from '@ui/features/common/modal/use-modal';
import { useNow } from '@ui/features/common/use-now';
import { getShortFreightLabel } from '@ui/features/common/utils';
import { useActionContext } from '@ui/features/project/pipelines/context/action-context';
import { FreightTimelineControllerContextType } from '@ui/features/project/pipelines/context/freight-timeline-controller-context';
import { ColorMap } from '@ui/features/stage/utils';
import { Freight, Stage } from '@ui/gen/api/v2/models';

import { useManualApprovalModal } from '../promotion/use-manual-approval-modal';

import { DeleteFreightModal } from './delete-freight-modal';
import { Arrival } from './freight-arrival-utils';
import styles from './freight-arrival.module.less';
import { FreightArtifactList } from './freight-artifact-list';
import { FreightStageBar } from './freight-stage-bar';
import { getFreightDiscoveredAt } from './get-freight-discovered-at';
import { OverflowText } from './overflow-text';
import { useSoakTimeCounter } from './use-soak-time-counter';

// Ring and border color for the selected card, from the freightline design.
const HIGHLIGHT_COLOR = '#4f8cff';

// Secondary text (age, grip), from the freightline design.
const MUTED_TEXT_CLASS = 'text-[#8c8c8c]';

// How often the card's age ("5 minutes") catches up with the time. It reads to
// the minute at best, and the card, being memoized, does not re-render for the
// timeline around it.
const AGE_REFRESH_MS = 60_000;

// Footer controls are squeezed into the card's 18px footer row.
const footerButtonStyle: CSSProperties = {
  height: 18,
  fontSize: 11,
  paddingInline: 4,
  borderRadius: 4
};

type FreightCardProps = {
  freight: Freight;
  viewingFreight?: Freight | null;
  setViewingFreight?(f: Freight | null): void;
  preferredFilter: FreightTimelineControllerContextType['preferredFilter'];
  inUse?: boolean; // is used by stages
  stagesInFreight: Stage[];
  stageColorMap: ColorMap;
  className?: string;
  promote?: boolean;
  onReviewAndPromote?(freightName: string): void;
  soakTime?: Duration;
  promotionEligible?: boolean;
  isPromotionEligibleLoading?: boolean;
  // the piece of freight its Warehouse discovered before this one, which the
  // artifacts are compared with to pick out what differs
  previousFreight?: Freight;
  // whether the artifacts name the Warehouse subscription they came from
  showSubscriptionNames?: boolean;
  // the subscriptions of the freight's Warehouse, to name the ones its
  // artifacts do not record
  subscriptions?: RepoSubscription[];
  // set while the freight is shown arriving
  arrival?: Arrival;
};

// Memoized, so that freight arriving re-renders only the cards it changes.
export const FreightCard = memo((props: FreightCardProps) => {
  const navigate = useNavigate();
  const actionContext = useActionContext();

  const freightName = props.freight?.metadata?.name || '';
  const freightAlias = props.freight?.alias;
  const showAlias = Boolean(props.preferredFilter?.showAlias && freightAlias);
  // What hovering the card's name shows: its alias, or its full name when
  // aliases are turned off or it has none.
  const freightTitle = showAlias ? freightAlias : freightName;

  const deleteFreightModal = useModal();

  const now = useNow(AGE_REFRESH_MS);

  const creation = useMemo(() => {
    const creationDate = getFreightDiscoveredAt(props.freight);

    if (!creationDate) {
      return { relative: '', abs: null };
    }

    return {
      relative: formatDistance(creationDate, now, { addSuffix: false })
        ?.replace('about', '')
        .trim(),
      abs: creationDate
    };
  }, [props.freight, now]);

  const isViewingFreight =
    props.viewingFreight?.metadata?.name === freightName ||
    actionContext?.action?.freight?.metadata?.name === freightName;

  const soakTime = useSoakTimeCounter(props.soakTime, props.freight?.metadata?.namespace);

  const frozenInitialSoakTime = useRef(props.soakTime);

  useEffect(() => {
    if (!frozenInitialSoakTime.current) {
      frozenInitialSoakTime.current = props.soakTime;
    }
  }, [props.soakTime]);

  const soakTimeFormatted = useMemo(() => (soakTime ? formatDuration(soakTime) : ''), [soakTime]);

  // Freight is promoted by dropping it on a Stage's node, and the list view
  // has none to drop it on
  const dragDisabled = props.preferredFilter?.view === 'list';

  const { attributes, listeners, setNodeRef, transform } = useDraggable({
    id: freightName || 'name',
    data: { originName: props.freight.origin?.name },
    disabled: dragDisabled
  });

  const showManualApproveModal = useManualApprovalModal();

  const dragStyle: CSSProperties | undefined = transform
    ? {
        transform: `translate3d(${transform.x}px, ${transform.y}px, 0) scale(1.05)`,
        zIndex: 9999,
        boxShadow: '0 4px 8px rgba(0,0,0,.1)'
      }
    : undefined;

  const highlightStyle: CSSProperties | undefined = isViewingFreight
    ? { borderColor: HIGHLIGHT_COLOR, boxShadow: `0 0 0 1px ${HIGHLIGHT_COLOR}` }
    : undefined;

  return (
    <div
      ref={setNodeRef}
      style={{ width: 'var(--freight-card-width, 150px)', ...dragStyle }}
      className={classNames('relative shrink-0 flex', props.arrival === 'slide' && styles.slot)}
    >
      <div
        className={classNames(
          'relative flex-1 min-w-0 flex flex-col overflow-hidden rounded-md border border-solid cursor-pointer py-1.5 pr-2 transition-colors',
          // the stage bar takes the left edge of a held card; without it, the
          // card is padded evenly
          props.inUse ? 'pl-3' : 'pl-2',
          // Card colors from the freightline design, but for the light
          // theme's border: a step lighter, so it does not stand out on the
          // translucent strip. The cards are opaque, so they read as raised
          // from it. Every card looks the same: the stage bar alone marks
          // freight a Stage holds.
          'bg-white border-gray-200 shadow-sm dark:shadow-none dark:bg-[#262626] dark:border-[#3d3d3d]',
          // one step past the card's border, so hovering shows without
          // outshining the selected highlight
          !highlightStyle && 'hover:border-gray-300 dark:hover:border-[#4d4d4d]',
          props.arrival && styles.card,
          props.arrival === 'slide' && styles.slide,
          props.className
        )}
        style={highlightStyle}
        onClick={(e) => {
          // React passes up clicks from the card's tooltips and menus, which
          // are drawn elsewhere in the page; only a click on the card itself
          // opens the freight.
          if (!e.currentTarget.contains(e.target as Node)) {
            return;
          }

          navigate(
            generatePath(paths.freight, {
              name: props.freight?.metadata?.namespace,
              freightName
            })
          );
        }}
      >
        <FreightStageBar
          stages={props.stagesInFreight}
          stageColorMap={props.stageColorMap}
          showColors={props.preferredFilter?.showColors}
        />

        {/* The alias is what a user recognizes a piece of freight by; the
            head of the generated name takes its place when aliases are turned
            off. The Warehouse is named once above its run of freight, not on
            every card. */}
        <Flex align='center' gap={4} className='h-5 min-w-0'>
          {/* a long alias fades out; hovering it names it whole */}
          <OverflowText
            text={showAlias ? freightAlias || '' : getShortFreightLabel(freightName)}
            title={freightTitle}
            slideOnHover={false}
            className='flex-1 min-w-0 text-[12px] leading-5'
          />
          <Dropdown
            trigger={['click']}
            menu={{
              items: [
                {
                  key: 'similar-freight',
                  label: 'Clone freight',
                  icon: <FontAwesomeIcon icon={faPlus} />,
                  onClick: (e) => {
                    e.domEvent.stopPropagation();
                    navigate(
                      `${generatePath(paths.warehouse, {
                        name: props.freight?.metadata?.namespace,
                        warehouseName: props.freight?.origin?.name,
                        tab: 'create-freight'
                      })}?clone-freight=${props.freight?.alias}`
                    );
                  }
                },
                {
                  key: 'manually-approve',
                  label: 'Manually Approve',
                  icon: <FontAwesomeIcon icon={faCheck} />,
                  onClick: (e) => {
                    e.domEvent.stopPropagation();
                    actionContext?.actManuallyApprove(props.freight);
                  }
                },
                {
                  key: 'delete-freight',
                  label: 'Delete Freight',
                  icon: <FontAwesomeIcon icon={faTrash} />,
                  onClick: (e) => {
                    e.domEvent.stopPropagation();
                    deleteFreightModal.show((modalProps) => (
                      <DeleteFreightModal
                        freight={props.freight}
                        onDelete={modalProps.hide}
                        {...modalProps}
                      />
                    ));
                  },
                  disabled: props.inUse
                }
              ]
            }}
          >
            {/* A plain button rather than AntD's, so it has no hover fill. It
                reaches past the header row and into the card's right padding
                to make a larger target, and is pulled left over the header gap
                so the dots sit close to the alias. */}
            <button
              type='button'
              aria-label='Freight actions'
              className='shrink-0 flex items-center justify-center w-6 h-7 -my-1 -ml-2 -mr-2 p-0 border-0 bg-transparent cursor-pointer text-[color:var(--kargo-color-text)]'
              onClick={(e) => e.stopPropagation()}
            >
              <FontAwesomeIcon icon={faEllipsisVertical} className='text-[12px]' />
            </button>
          </Dropdown>
        </Flex>

        {/* at least two artifact rows tall (2 x 20px + 2px gap), so a card with
            one artifact matches the height of one with two */}
        <div className='flex flex-col gap-[2px] mt-1 min-w-0 min-h-[42px]'>
          <FreightArtifactList
            freight={props.freight}
            previousFreight={props.previousFreight}
            showSubscriptionNames={props.showSubscriptionNames}
            subscriptions={props.subscriptions}
          />
        </div>

        <div
          className='mt-auto pt-1 min-w-0'
          // While promoting, the footer is the Select button's, and a click
          // there never opens the freight -- not even while the button is
          // loading, when AntD drops the click before its handler sees it.
          onClick={props.promote ? (e) => e.stopPropagation() : undefined}
        >
          {props.promote ? (
            <Tooltip
              title={
                !props.promotionEligible && !props.isPromotionEligibleLoading
                  ? soakTimeFormatted
                    ? `Soak: ${soakTimeFormatted}`
                    : 'Non-approved freight'
                  : ''
              }
            >
              <Button
                className={classNames('w-full', { 'opacity-70': !props.promotionEligible })}
                style={footerButtonStyle}
                type='primary'
                size='small'
                onClick={() => {
                  const freight = freightName;
                  const stage = actionContext?.action?.stage?.metadata?.name || '';
                  const projectName = props.freight?.metadata?.namespace || '';

                  if (props.promotionEligible) {
                    props.onReviewAndPromote?.(freightName);
                    return;
                  }

                  showManualApproveModal({
                    freight,
                    stage,
                    projectName,
                    onApprove: () => {
                      navigate(
                        generatePath(paths.promote, {
                          name: projectName,
                          freight: freight,
                          stage
                        })
                      );
                    }
                  });
                }}
                loading={props.isPromotionEligibleLoading}
                icon={
                  !props.promotionEligible && !props.isPromotionEligibleLoading ? (
                    <FontAwesomeIcon
                      icon={soakTimeFormatted ? faHourglass : faTriangleExclamation}
                    />
                  ) : undefined
                }
              >
                Select
              </Button>
            </Tooltip>
          ) : (
            <Flex align='center' justify='space-between' gap={4} className='h-[18px] min-w-0'>
              <span
                className={classNames('truncate text-[11px] leading-[18px]', MUTED_TEXT_CLASS)}
                title={creation.abs?.toString()}
              >
                {creation.relative}
              </span>
              <div
                {...listeners}
                {...attributes}
                className={classNames(
                  'shrink-0 flex items-center justify-center w-7 h-6 -my-[3px] -mr-1.5',
                  dragDisabled
                    ? 'cursor-not-allowed opacity-40'
                    : 'cursor-grab active:cursor-grabbing',
                  MUTED_TEXT_CLASS
                )}
                title={dragDisabled ? 'Drag to promote in the graph view' : undefined}
                onClick={(e) => e.stopPropagation()}
                onMouseEnter={(e) => e.stopPropagation()}
                // no focus on press, or pressing Shift mid-drag rings the grip
                onMouseDown={(e) => e.preventDefault()}
              >
                <FontAwesomeIcon icon={faGrip} className='text-[11px]' />
              </div>
            </Flex>
          )}
        </div>

        {/* last, so that it glows over the card's content */}
        {props.arrival && <div aria-hidden className={styles.glow} />}
      </div>
    </div>
  );
});
