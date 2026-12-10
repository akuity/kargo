import { useDndContext } from '@dnd-kit/core';
import { faArrowLeft, faChevronLeft, faChevronRight } from '@fortawesome/free-solid-svg-icons';
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome';
import classNames from 'classnames';
import { CSSProperties, useCallback, useContext, useMemo, useState } from 'react';
import { generatePath, useNavigate } from 'react-router-dom';

import { paths } from '@ui/config/paths';
import { ColorContext } from '@ui/context/colors';
import { WarehouseExpanded } from '@ui/extend/types';
import { BaseHeader } from '@ui/features/common/layout/base-header';
import { useNow } from '@ui/features/common/use-now';
import { IAction, useActionContext } from '@ui/features/project/pipelines/context/action-context';
import { useDictionaryContext } from '@ui/features/project/pipelines/context/dictionary-context';
import { useFreightTimelineControllerContext } from '@ui/features/project/pipelines/context/freight-timeline-controller-context';
import {
  floatingSurfaceBorderColor,
  floatingSurfaceClassName,
  solidSurfaceClassName
} from '@ui/features/project/pipelines/floating-surface';
import { Freight, Stage } from '@ui/gen/api/v2/models';

import { getArrival, isGroupArriving } from './freight-arrival-utils';
import { getPreviousFreight } from './freight-artifact-changes-utils';
import { FreightCard } from './freight-card';
import { FreightExpandTile } from './freight-expand-tile';
import { FreightTimelineEmpty } from './freight-timeline-empty';
import { FreightWarehouseGroup } from './freight-warehouse-group';
import {
  getFocusedWarehouse,
  groupByWarehouse,
  takeFreight
} from './freight-warehouse-group-utils';
import { PromotionModeHeader } from './promotion-mode-header';
import { getShowSubscriptionNames } from './subscription-label-utils';
import { FilteredFreight, useFilteredFreights } from './use-filtered-freights';
import { useFreightArrivals } from './use-freight-arrivals';
import { ARROW_BUTTON_WIDTH, useFreightCarousel } from './use-freight-carousel';
import { usePromotionEligibleFreight } from './use-promotion-eligible-freight';
import { useSoakTime } from './use-soak-time';

import './freight-timeline.less';

// Sits left of the viewport, as far from the Warehouse header's icon as the
// header's own gap (6px), over the left scroll arrow's column.
const backButtonClassName =
  'absolute right-full top-0 mr-1.5 z-10 flex items-center justify-center w-5 h-5 p-0 border-0 bg-transparent cursor-pointer text-xs text-[color:var(--kargo-color-text-secondary)] hover:text-[color:var(--kargo-color-text)]';

// One list for every card of freight no Stage holds, so that the memoized
// cards see the same one each time.
const noStages: Stage[] = [];

// How often the cards' ages ("5 minutes") catch up with the time. They read to
// the minute at best.
const AGE_REFRESH_MS = 60_000;

export const FreightTimeline = (props: {
  freights: Freight[];
  project: string;
  warehouses: WarehouseExpanded[];
  hasWarehouseController: boolean;
  // whether `freights` has been listed yet, so that what it holds when it
  // first has been does not animate as arriving
  freightsLoaded: boolean;
}) => {
  const navigate = useNavigate();

  const colorContext = useContext(ColorContext);
  const freightTimelineControllerContext = useFreightTimelineControllerContext();
  const dictionaryContext = useDictionaryContext();
  const actionContext = useActionContext();

  if (!freightTimelineControllerContext) {
    throw new Error('missing context freightTimelineControllerContext');
  }

  const { preferredFilter, setPreferredFilter } = freightTimelineControllerContext;

  const isPromotionMode =
    actionContext?.action?.type === IAction.PROMOTE ||
    actionContext?.action?.type === IAction.PROMOTE_DOWNSTREAM;

  // the Warehouse the freight timeline is narrowed to, if any
  const focusedWarehouse = getFocusedWarehouse(
    preferredFilter.freightTimelineWarehouse,
    isPromotionMode
  );
  const isFocused = Boolean(focusedWarehouse);

  const setFocusedWarehouse = (freightTimelineWarehouse: string) =>
    setPreferredFilter({ ...preferredFilter, freightTimelineWarehouse });

  const { promotionEligibleFreight, ...getPromotionEligibleFreightQuery } =
    usePromotionEligibleFreight(props.project);

  const soakTime = useSoakTime(props.freights);

  // One clock for every card, so that their ages change together.
  const now = useNow(AGE_REFRESH_MS);

  // From every piece of freight rather than the filtered ones, so filtering
  // the timeline does not change what a card's artifacts are compared with.
  const previousFreight = useMemo(() => getPreviousFreight(props.freights), [props.freights]);

  // A Map rather than an object: freight from a deleted Warehouse named, say,
  // "constructor" would otherwise read what objects inherit.
  const subscriptionsByWarehouse = useMemo(
    () =>
      new Map(
        props.warehouses.map((warehouse) => [
          warehouse?.metadata?.name || '',
          warehouse?.spec?.subscriptions || []
        ])
      ),
    [props.warehouses]
  );

  const showSubscriptionNames = getShowSubscriptionNames(
    preferredFilter.showSubscriptionNames,
    props.warehouses
  );

  const [viewingFreight, setViewingFreight] = useState<Freight | null>(null);

  const promotingStage = actionContext?.action?.stage?.metadata?.name || '';

  // The same function for every card and every render, so the memoized cards
  // are not re-rendered for a new one.
  const reviewAndPromote = useCallback(
    (freightName: string) =>
      navigate(
        generatePath(paths.promote, {
          name: props.project,
          freight: freightName,
          stage: promotingStage
        })
      ),
    [navigate, props.project, promotingStage]
  );

  const filteredFreights = useFilteredFreights(props.freights, preferredFilter);

  const {
    viewportRef,
    stripRef,
    cardWidth,
    offset,
    visibleCount,
    slideLeft,
    slideRight,
    canSlideLeft,
    canSlideRight
  } = useFreightCarousel(filteredFreights.length, preferredFilter, isPromotionMode);

  // From every piece of freight the page listed, keyed by the server-side
  // Warehouse filter it was listed with, rather than the filtered timeline:
  // what the other filters hide, or paging reveals, has not arrived. The card
  // that slides in is the newest the filtered timeline shows. Freight arriving
  // while the strip is paged away lands out of sight, so it does not animate
  // there.
  const arrivals = useFreightArrivals(
    props.freights,
    filteredFreights,
    (preferredFilter.warehouses || []).join(','),
    props.freightsLoaded,
    offset === 0
  );

  const dndContext = useDndContext();
  const isDragging = !!dndContext.active;

  const isEmpty = filteredFreights.length === 0;
  const groups = groupByWarehouse(filteredFreights);
  // Name each Warehouse above its freight only when there is more than one.
  // A project with a single Warehouse can still hold freight left by a
  // deleted one, which then needs its name too.
  const withHeader = props.warehouses.length > 1 || groups.length > 1;

  const filtersActive =
    preferredFilter.sources.length > 0 ||
    preferredFilter.warehouses.length > 0 ||
    preferredFilter.timerange !== 'all-time' ||
    preferredFilter.hideUnusedFreights ||
    isFocused;

  const renderFreight = (freight: FilteredFreight) => {
    const freightSoakTime = soakTime?.[freight?.metadata?.name || ''];

    const promotionEligible = Boolean(
      promotionEligibleFreight?.find((f) => f?.metadata?.name === freight?.metadata?.name)
    );

    if (freight.count && freight.count > 0) {
      return (
        <FreightExpandTile
          key={`expand-tile-${freight?.metadata?.uid}-${freight?.count}`}
          count={freight.count}
        />
      );
    }

    return (
      <FreightCard
        key={`${freight?.metadata?.uid}-${freight?.count}`}
        className='h-full'
        stagesInFreight={
          dictionaryContext?.freightInStages?.[freight?.metadata?.name || ''] || noStages
        }
        freight={freight}
        preferredFilter={preferredFilter}
        setViewingFreight={setViewingFreight}
        viewingFreight={viewingFreight}
        inUse={(dictionaryContext?.freightInStages[freight?.metadata?.name || '']?.length || 0) > 0}
        stageColorMap={colorContext.stageColorMap}
        promote={isPromotionMode}
        isPromotionEligibleLoading={getPromotionEligibleFreightQuery.isFetching}
        promotionEligible={promotionEligible}
        onReviewAndPromote={reviewAndPromote}
        soakTime={freightSoakTime}
        previousFreight={previousFreight[freight?.metadata?.name || '']}
        showSubscriptionNames={showSubscriptionNames}
        subscriptions={subscriptionsByWarehouse.get(freight?.origin?.name || '')}
        arrival={getArrival(freight, arrivals)}
        now={now}
      />
    );
  };

  return (
    <>
      <div
        className={isPromotionMode ? 'absolute top-0 right-0 bottom-0 left-0 z-20' : ''}
        style={isPromotionMode ? { backgroundColor: 'rgba(0,0,0,.4)' } : {}}
        onClick={() => actionContext?.cancel()}
      />
      {actionContext?.action && (
        <div className='z-20 absolute top-0 left-0 right-0'>
          <BaseHeader>
            <PromotionModeHeader
              loading={getPromotionEligibleFreightQuery.isFetching}
              className='bg-[var(--kargo-topbar-bg)] space-x-2'
            />
          </BaseHeader>
        </div>
      )}
      <div
        className={classNames(
          'freightTimeline',
          // promote mode dims the page under the timeline but not the
          // timeline itself
          isPromotionMode ? solidSurfaceClassName : floatingSurfaceClassName,
          'py-2 flex relative z-20'
        )}
        style={{ borderBottom: `1px solid ${floatingSurfaceBorderColor}` }}
      >
        {isEmpty && isFocused && (
          // room for the back arrow, where the left scroll arrow would be
          <div className='shrink-0 mx-1' style={{ width: ARROW_BUTTON_WIDTH }} />
        )}

        {!isEmpty && (
          <div
            className='flex items-stretch shrink-0 cursor-pointer select-none text-gray-500 dark:text-neutral-400 hover:text-gray-700 dark:hover:text-neutral-200 mx-1'
            style={{ width: ARROW_BUTTON_WIDTH, opacity: canSlideLeft ? 1 : 0.4 }}
            onClick={() => {
              if (canSlideLeft) slideLeft();
            }}
          >
            <div className='m-auto'>
              <FontAwesomeIcon icon={faChevronLeft} />
            </div>
          </div>
        )}

        <div className='flex-1 min-w-0 relative'>
          {isFocused && (
            // Just outside the viewport, which would clip it, level with the
            // Warehouse header, so the header's icon stays in line with the
            // cards as it does across all Warehouses. Shown when no freight
            // is left too, as the way back.
            <button
              type='button'
              aria-label='Show freight from all Warehouses'
              title='Show freight from all Warehouses'
              className={backButtonClassName}
              onClick={() => setFocusedWarehouse('')}
            >
              <FontAwesomeIcon icon={faArrowLeft} />
            </button>
          )}

          <div
            ref={viewportRef}
            className={classNames('h-full relative', {
              'overflow-hidden': !isDragging
            })}
          >
            {isEmpty && (
              <FreightTimelineEmpty
                filtered={filtersActive}
                hasWarehouses={props.warehouses.length > 0}
                hasWarehouseController={props.hasWarehouseController}
                promotionMode={isPromotionMode}
              />
            )}

            <div
              ref={stripRef}
              // positioned, so each group can measure where it sits in the strip
              className='relative flex gap-1 transition-transform duration-300 ease-out'
              style={
                {
                  transform: `translateX(-${offset}px)`,
                  width: 'max-content',
                  '--freight-card-width': `${cardWidth}px`
                } as CSSProperties
              }
            >
              {takeFreight(groups, visibleCount).map((group, index) => (
                <FreightWarehouseGroup
                  key={group.key}
                  warehouse={group.warehouse}
                  withHeader={withHeader}
                  color={colorContext.warehouseColorMap?.[group.warehouse]}
                  offset={offset}
                  cardWidth={cardWidth}
                  onShowOnly={
                    // while promoting, the timeline shows what the Stage can
                    // take, whichever Warehouse it was narrowed to
                    isFocused || isPromotionMode || !group.warehouse
                      ? undefined
                      : () => setFocusedWarehouse(group.warehouse)
                  }
                  focused={isFocused}
                  // from the whole group, not the part of it on screen
                  arriving={isGroupArriving(groups[index].freights, arrivals)}
                >
                  {group.freights.map(renderFreight)}
                </FreightWarehouseGroup>
              ))}
            </div>
          </div>
        </div>

        {!isEmpty && (
          <div
            className='flex items-stretch shrink-0 cursor-pointer select-none text-gray-500 dark:text-neutral-400 hover:text-gray-700 dark:hover:text-neutral-200 mx-1'
            style={{ width: ARROW_BUTTON_WIDTH, opacity: canSlideRight ? 1 : 0.4 }}
            onClick={() => {
              if (canSlideRight) slideRight();
            }}
          >
            <div className='m-auto'>
              <FontAwesomeIcon icon={faChevronRight} />
            </div>
          </div>
        )}
      </div>
    </>
  );
};
