import { Round } from './promotion-rollout';

// A round that did not succeed can be retried by promoting the same Freight to
// the Stage again, which fans out a fresh round.
const failedPhases = ['Failed', 'Errored', 'Aborted'];

export const isRoundFailed = (phase?: string) => failedPhases.includes(phase || '');

// A round that succeeded can still have left Targets behind -- as many as its
// update strategy tolerates failing -- and those are as worth another go as
// the Targets of a round that failed outright.
export const isRoundRetryable = (phase?: string, unsuccessfulTargets = 0) =>
  isRoundFailed(phase) || (phase === 'Succeeded' && unsuccessfulTargets > 0);

// The Ready condition reason a round carries while it waits for its Stage to
// let it start. A Stage holds its next round for as long as the Freight it is
// on is still being verified, so a round may wait as long as a verification
// runs -- which is the round working as intended, not one in trouble.
const awaitingStageReason = 'AwaitingStage';

export type RoundBlock = { title: string; description: string };

// hasFannedOut reports whether a round got as far as its Targets: it recorded
// one, or a tally of them.
const hasFannedOut = (round?: Round): boolean =>
  !!round?.status?.targets?.length || !!round?.status?.summary;

const readyCondition = (round?: Round) =>
  round?.status?.conditions?.find((condition) => condition.type === 'Ready');

// isRoundAwaitingStage reports whether a round is waiting for its Stage to let
// it start. It has attempted no Target, and nothing is wrong with it: it is
// Pending in the way a Promotion is Pending while its Stage verifies the
// Freight it is on, and is shown the same way -- as a round that is Pending,
// with no warning about it.
export const isRoundAwaitingStage = (round?: Round): boolean => {
  if (hasFannedOut(round)) {
    return false;
  }
  const ready = readyCondition(round);
  return ready?.status === 'False' && ready.reason === awaitingStageReason;
};

// roundBlock explains, in words meant for a person, why a round never fanned
// out. A round that did fan out and then had children fail is not blocked --
// its Targets show the outcome -- so a round that recorded any Target or
// summary yields nothing even if its Ready condition is False. Nor is a round
// that is only waiting for its Stage to let it start: its Ready condition is
// False for the length of the wait, and it is not stuck. The Ready message is
// written for operators, and is passed through under a general heading.
export const roundBlock = (round?: Round): RoundBlock | undefined => {
  if (hasFannedOut(round) || isRoundAwaitingStage(round)) {
    return undefined;
  }
  const ready = readyCondition(round);
  if (ready?.status !== 'False' || !ready.message) {
    return undefined;
  }
  return { title: 'Promotion to this Stage cannot progress', description: ready.message };
};

type RoundTargetRow = {
  name: string;
  promotion?: string;
  phase?: string;
};

// targetRows merges the Targets a round names (spec.targets, the resolved
// snapshot) with what has become of each (status.targets, written as child
// Promotions are created). A Target with no status entry simply has no child
// Promotion yet.
export const targetRows = (round?: Round): RoundTargetRow[] => {
  const byName = new Map<string, RoundTargetRow>();
  for (const target of round?.spec?.targets || []) {
    if (target?.name) {
      byName.set(target.name, { name: target.name });
    }
  }
  for (const target of round?.status?.targets || []) {
    if (target?.name) {
      byName.set(target.name, {
        name: target.name,
        promotion: target.promotion,
        phase: target.phase
      });
    }
  }
  return [...byName.values()];
};
