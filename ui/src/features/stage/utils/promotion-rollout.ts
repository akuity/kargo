import { generatePath } from 'react-router-dom';

import { paths } from '@ui/config/paths';
import {
  PromotionStatusPhase,
  isPromotionPhaseTerminal
} from '@ui/features/common/promotion-status/utils';
import {
  StageConditionStatus,
  StageConditionType,
  hasCondition
} from '@ui/features/common/stage-status/utils';
import { PromotionRollout, Stage } from '@ui/gen/api/v2/models';

// Round is one fan-out of a Stage's promotion across the Targets it governs,
// in the one shape every round view takes: the list of rounds, a round's
// detail, the Targets tab, the progress bar. A Stage fans out through
// PromotionRollouts, so a round is a PromotionRollout.
export type Round = PromotionRollout;

// isNumberedRound tells whether a round carries its number among its Stage's
// rollouts, which is what it is read back by. A round without one cannot be
// read back.
export const isNumberedRound = (round?: Round): round is Round & { number: number } =>
  typeof round?.number === 'number';

// RoundIdentity is what a round is known by where it is listed or opened: a
// short label, and a hint for whoever wants more than the label says.
export type RoundIdentity = { label: string; hint?: string };

// roundIdentity names a round the way a reader would refer to it. A rollout
// is known by its number among its Stage's rollouts, which is also what it is
// read back by; its name identifies nothing a reader can follow, so it is
// kept as a hint, for matching the rollout to a Stage's status or a log line.
// One without a number has only its name.
export const roundIdentity = (round?: Round): RoundIdentity =>
  isNumberedRound(round)
    ? { label: `#${round.number}`, hint: round.metadata?.name }
    : { label: round?.metadata?.name || '' };

// roundMessage is what a round has to say for itself beyond its phase and its
// tally of Targets. A rollout that succeeded has nothing to add: its message
// only counts the Promotions that succeeded, which the tally beside it already
// does. Any other rollout's message says what it is waiting on or why it did
// not succeed.
export const roundMessage = (round?: Round): string | undefined =>
  round?.status?.phase === 'Succeeded' ? undefined : round?.status?.message || undefined;

export const rolloutPath = (project: string, stageName: string, number: number) =>
  generatePath(paths.promotionRollout, {
    name: project,
    stageName,
    promotionRolloutNumber: String(number)
  });

// roundPath is where a round is read: a page of its own inside the Stage's
// Promotions tab, addressed by its number. A round without one has nowhere to
// lead.
export const roundPath = (project: string, stageName: string, round?: Round): string | undefined =>
  isNumberedRound(round) ? rolloutPath(project, stageName, round.number) : undefined;

// promotedRoundPath is where to land after promoting to a Stage with Targets.
// The server answers with the PromotionRollout it created, which the generated
// client may type as a Promotion, so it is read for its number alone.
export const promotedRoundPath = (
  project: string,
  stageName: string,
  created?: { metadata?: { name?: string }; number?: number }
): string | undefined => roundPath(project, stageName, { number: created?.number });

// A rollout is finished once its phase is one it does not come back from. The
// phases are the Promotion's own, so the Promotion's test serves.
export const isRolloutFinished = (rollout?: PromotionRollout) =>
  isPromotionPhaseTerminal(rollout?.status?.phase as PromotionStatusPhase);

// isRolloutAbortRequested tells whether a round is a rollout someone has
// asked to abort. The server serves the request as the annotation a Promotion
// carries for the same, and keeps it once the rollout has finished.
export const isRolloutAbortRequested = (round?: Round): boolean =>
  !!round?.metadata?.annotations?.['kargo.akuity.io/abort'];

// isRolloutAborting tells whether a round is a rollout asked to abort that has
// yet to stop: its running Promotions are being aborted, and it ends once
// they have.
export const isRolloutAborting = (round?: Round): boolean =>
  isRolloutAbortRequested(round) &&
  !isPromotionPhaseTerminal(round?.status?.phase as PromotionStatusPhase);

// canAbortRollout tells whether a round is a rollout that can still be
// aborted: one that is Pending or Running and that no one has asked to abort
// yet. One without a number cannot be addressed to abort. Whether the user may
// abort it is the server's to say: aborting takes the promote verb on the Stage.
export const canAbortRollout = (round?: Round): boolean =>
  isNumberedRound(round) &&
  abortablePhases.includes(round.status?.phase || 'Pending') &&
  !isRolloutAbortRequested(round);

const abortablePhases = ['Pending', 'Running'];

// rolloutCompareFn orders one Stage's PromotionRollouts newest first. A
// rollout's number is its position among its Stage's rollouts.
export const rolloutCompareFn = (lhs: PromotionRollout, rhs: PromotionRollout) =>
  (rhs.number || 0) - (lhs.number || 0);

// LatestRollouts is where one Stage stands: the rollout it is promoting
// through, if any, and the newest that has finished, if any.
export type LatestRollouts = {
  unfinished?: PromotionRollout;
  finished?: PromotionRollout;
};

// latestRolloutsByStage sorts a list of PromotionRollouts by Stage and keeps
// each Stage's latest. The list may be a whole Project's, and may hold more
// than the latest of each Stage, so it serves a page of history as well as
// the server's own list of latest rollouts.
export const latestRolloutsByStage = (
  rollouts: PromotionRollout[]
): Record<string, LatestRollouts> => {
  // A Stage may be named for anything an object inherits, "constructor" for
  // one, so the dictionary inherits nothing for such a name to collide with.
  const byStage: Record<string, LatestRollouts> = Object.create(null);
  for (const rollout of [...rollouts].sort(rolloutCompareFn)) {
    const stageName = rollout.spec?.stage;
    if (!stageName) {
      continue;
    }
    const latest = (byStage[stageName] ??= {});
    if (isRolloutFinished(rollout)) {
      latest.finished ??= rollout;
    } else {
      latest.unfinished ??= rollout;
    }
  }
  return byStage;
};

// currentRollout is the rollout that best describes what a Stage is doing
// right now: the one in flight, else the newest that finished. A Stage names
// no current rollout of its own, so this is read off the list.
export const currentRollout = (latest?: LatestRollouts): PromotionRollout | undefined =>
  latest?.unfinished ?? latest?.finished;

// isStagePromoting reports whether a Stage says it is promoting. For a
// target-aware Stage this condition is the Stage's only word on a rollout in
// flight.
export const isStagePromoting = (stage?: Stage): boolean =>
  hasCondition(
    StageConditionType.Promoting,
    StageConditionStatus.True,
    stage?.status?.conditions || []
  ).isActive;

// shouldPollRollouts decides whether a list of rollouts can still change by
// itself. PromotionRollouts live in the database, which offers no watch, so a
// list is read again on a timer -- but only while something is in flight: a
// rollout in the list has yet to finish, or a Stage says it is promoting. The
// second covers a rollout the list has not shown yet.
export const shouldPollRollouts = (stages: Stage[], rollouts: PromotionRollout[]): boolean =>
  rollouts.some((rollout) => !isRolloutFinished(rollout)) || stages.some(isStagePromoting);

// recordedRollouts names the last rollout each Stage has recorded, as one
// string to compare. A rollout can start and finish between two reads of a
// list, or while nothing is reading it; the Stage, which is watched, then
// records a rollout the list has not caught up with. A change in this string
// is the sign that a list is due another read.
export const recordedRollouts = (stages: Stage[]): string =>
  stages
    .map((stage) => `${stage.metadata?.name}=${stage.status?.lastPromotionRollout?.name || ''}`)
    .sort()
    .join(',');
