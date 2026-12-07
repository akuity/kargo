import {
  Announcements,
  CollisionDetection,
  DndContext,
  defaultAnnouncements,
  rectIntersection
} from '@dnd-kit/core';
import React, { useEffect, useState } from 'react';
import { generatePath, useNavigate } from 'react-router-dom';

import { paths } from '@ui/config/paths';
import {
  usePromoteDownstream,
  usePromoteToStage,
  useQueryFreightsRest
} from '@ui/gen/api/v2/core/core';

import { useDictionaryContext } from '../../context/dictionary-context';
import { isStageControlFlow } from '../../nodes/stage-meta-utils';
import { useManualApprovalModal } from '../use-manual-approval-modal';

import {
  canPromoteInstantly,
  InstantPromoteContext,
  isInstantPromoteHeld
} from './instant-promote';

// The overlay shows why a Stage can't take the freight only on screen, so a
// rejected drop says it to assistive technology too, in place of the error
// toast that used to follow it. The checks run in the overlay's order.
const announcements: Announcements = {
  ...defaultAnnouncements,
  onDragEnd: (args) => {
    const originName = args.active.data.current?.originName;

    if (args.over && !args.over.data.current?.requestedFreightNames?.includes(originName)) {
      return `Can't promote here. Not connected to the ${originName} Warehouse.`;
    }

    if (args.over?.data.current?.promotionWindowClosed) {
      return `Can't promote to ${args.over.id}. Its promotion window is closed.`;
    }

    return defaultAnnouncements.onDragEnd(args);
  }
};

type Props = React.PropsWithChildren & {
  projectName: string;
  // the freight timeline, which floats over the graph
  timeline?: HTMLElement | null;
};

export const DndPromotionContext = ({ children, projectName, timeline }: Props) => {
  const navigate = useNavigate();
  const dictionaryContext = useDictionaryContext();
  const [stage, setStage] = useState<string>();
  const [freight, setFreight] = useState<string>();
  const [instant, setInstant] = useState(false);

  const [dragging, setDragging] = useState(false);
  const [instantHeld, setInstantHeld] = useState(false);

  const query = useQueryFreightsRest(
    projectName || '',
    { stage },
    { query: { enabled: !!stage && !!freight } }
  );

  const showManualApproveModal = useManualApprovalModal();

  const promoteToStageMutation = usePromoteToStage();
  const promoteDownstreamMutation = usePromoteDownstream();

  // Pointer events carry Shift too, catching one pressed while the page had no
  // focus.
  useEffect(() => {
    if (!dragging) {
      return;
    }

    const track = (event: Event) => setInstantHeld(isInstantPromoteHeld(event));
    const release = () => setInstantHeld(false);

    window.addEventListener('keydown', track);
    window.addEventListener('keyup', track);
    window.addEventListener('pointermove', track);
    window.addEventListener('blur', release);

    return () => {
      window.removeEventListener('keydown', track);
      window.removeEventListener('keyup', track);
      window.removeEventListener('pointermove', track);
      window.removeEventListener('blur', release);
    };
  }, [dragging]);

  // errors are shown by the query client, as for every mutation
  const promoteInstantly = (stageName: string, freightName: string) => {
    const targetStage = dictionaryContext?.stageByName?.[stageName];
    const payload = { project: projectName, stage: stageName, data: { freight: freightName } };

    if (targetStage && isStageControlFlow(targetStage)) {
      promoteDownstreamMutation.mutate(payload);
      return;
    }

    promoteToStageMutation.mutate(payload);
  };

  useEffect(() => {
    // the query might be triggered from another place, so we need to watch stage and freight too
    if (query.data?.data && stage && freight) {
      const promotionEligibleFreight = query?.data?.data?.groups?.['']?.items || [];

      const promotionEligible = Boolean(
        promotionEligibleFreight?.find((i) => i?.metadata?.name === freight)
      );

      const promote = () => {
        if (instant) {
          promoteInstantly(stage, freight);
          return;
        }

        navigate(
          generatePath(paths.promote, {
            name: projectName,
            freight: freight,
            stage: stage
          })
        );
      };

      // handled once: live Freight updates change this query's data, and would
      // run it again while the approval dialog is open
      setStage(undefined);
      setFreight(undefined);
      setInstant(false);

      if (promotionEligible) {
        promote();
      } else {
        // Shift skips the review drawer, never the manual approval
        showManualApproveModal({
          freight,
          stage,
          projectName,
          onApprove: promote
        });
      }
    }
  }, [query.data?.data, stage, freight, instant]);

  // The timeline floats over the graph, so a Stage panned under it would still
  // take a drop. Nothing does while the pointer is over the timeline.
  const collisionDetection: CollisionDetection = (args) => {
    const timelineBottom = timeline?.getBoundingClientRect().bottom ?? 0;

    if (args.pointerCoordinates && args.pointerCoordinates.y < timelineBottom) {
      return [];
    }

    return rectIntersection(args);
  };

  const endDrag = () => {
    setDragging(false);
    setInstantHeld(false);
  };

  return (
    <DndContext
      autoScroll={false}
      accessibility={{ announcements }}
      collisionDetection={collisionDetection}
      onDragStart={({ activatorEvent }) => {
        if (!canPromoteInstantly(activatorEvent)) {
          return;
        }

        setDragging(true);
        // Shift may be down before the drag starts
        setInstantHeld(isInstantPromoteHeld(activatorEvent));
      }}
      onDragCancel={endDrag}
      onDragEnd={({ active, over }) => {
        endDrag();

        // dropped outside of any stage -- nothing to do
        if (!over) {
          return;
        }

        const stageName = over.id as string;
        const originName = active?.data?.current?.originName;
        const requestedFreightNames: string[] = over.data?.current?.requestedFreightNames || [];

        // a closed promotion window forbids promotion of this Stage entirely --
        // the API would reject it at admission, so don't even start the flow. The
        // overlay already marked the Stage as frozen for the whole drag, so there
        // is nothing left to tell the user here
        if (over.data?.current?.promotionWindowClosed) {
          return;
        }

        // make sure that the freight can be promoted to this stage by checking
        // the origin. The overlay already told the user why it can't while
        // they hovered, so a rejected drop does nothing
        if (requestedFreightNames.includes(originName)) {
          setStage(stageName);
          setFreight(active.id as string);
          setInstant(instantHeld);
        }
      }}
    >
      <InstantPromoteContext.Provider value={instantHeld}>
        {children}
      </InstantPromoteContext.Provider>
    </DndContext>
  );
};
