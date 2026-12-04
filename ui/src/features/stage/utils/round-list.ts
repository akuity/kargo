import {
  PhaseFilter,
  PromotionPhase,
  RoundTargetPhase,
  isPromotionPhase,
  roundTargetPhaseLabel,
  roundTargetPhases,
  unreachedPhase
} from '@ui/features/common/promotion-status/promotion-phase';
import { RoundSummary, summaryKey } from '@ui/features/common/promotion-status/round-progress';
import { Freight } from '@ui/gen/api/v2/models';
import { parseDate } from '@ui/utils/dates';

import { Round } from './promotion-rollout';

// roundPhase is the phase a round is in. A round that has not been acted on
// yet records none, and is in effect Pending.
export const roundPhase = (round?: Round): PromotionPhase => {
  const phase = round?.status?.phase;
  return isPromotionPhase(phase) ? phase : 'Pending';
};

// roundSummary is the tally of the Targets a round names. The summary a round
// records counts only the Targets it has promoted to, so the rest are added
// here as what unreachedPhase makes of them: pending while the round is still
// fanning out, and not attempted once it has ended without getting to them. A
// round is then tallied over every Target it names, the way its detail
// tallies it. A round that has not fanned out at all records no summary, and
// every Target it names is counted that way.
export const roundSummary = (round?: Round): RoundSummary => {
  const named = round?.spec?.targets?.length || 0;
  const recorded: RoundSummary | undefined = round?.status?.summary;
  const unreached = summaryKey(unreachedPhase(round?.status?.phase));
  if (!recorded) {
    return { [unreached]: named };
  }
  const reached = roundTargetPhases.reduce(
    (sum, phase) => sum + Math.max(0, recorded[summaryKey(phase)] ?? 0),
    0
  );
  return named > reached
    ? { ...recorded, [unreached]: (recorded[unreached] ?? 0) + named - reached }
    : recorded;
};

// TargetsTally is a round's outcome as the Targets column says it: a figure per
// phase, over how many Targets the round named.
export type TargetsTally = {
  total: number;
  parts: { phase: RoundTargetPhase; count: number }[];
};

// targetsTally reads "130 succeeded · 6 failed / 136" once rendered. Succeeded
// leads, because it is the figure a reader looks for, and it is kept even at
// zero so the column reads the same from row to row. Every other non-empty
// phase follows in presentation order, so a round still fanning out shows how
// far it has got rather than only what has succeeded.
export const targetsTally = (summary: RoundSummary): TargetsTally => {
  const counts = roundTargetPhases.map((phase) => ({
    phase,
    count: Math.max(0, summary[summaryKey(phase)] ?? 0)
  }));
  const total = counts.reduce((sum, { count }) => sum + count, 0);
  if (!total) {
    return { total: 0, parts: [] };
  }
  return { total, parts: counts.filter(({ phase, count }) => phase === 'Succeeded' || count > 0) };
};

// describeTargets is that same tally as one string, for a tooltip or a label.
export const describeTargets = (tally: TargetsTally): string => {
  if (!tally.total) {
    return 'no Targets';
  }
  const parts = tally.parts.map(
    ({ phase, count }) => `${count} ${roundTargetPhaseLabel(phase).toLowerCase()}`
  );
  return `${parts.join(' · ')} / ${tally.total}`;
};

// roundDurationMs is how long a round took, or how long it has been going.
// Clock skew between the control plane and the browser can put `now` behind the
// start, and showing a negative duration would be worse than showing none.
export const roundDurationMs = (round?: Round, now: number = Date.now()): number | undefined => {
  const started = parseDate(round?.status?.startedAt);
  if (!started) {
    return undefined;
  }
  const finished = parseDate(round?.status?.finishedAt);
  const elapsed = (finished?.getTime() ?? now) - started.getTime();
  return elapsed < 0 ? undefined : elapsed;
};

// chipPhases is the order the filter chips are offered in: what is still
// moving, then what finished well, then what did not.
const chipPhases: readonly PromotionPhase[] = [
  'Running',
  'Pending',
  'Succeeded',
  'Failed',
  'Errored',
  'Aborted'
];

// alwaysOffered phases keep their chip even at zero, so a reader can see that
// nothing is running, or that nothing has failed, rather than having to infer
// it from a chip that is not there. The rest appear only once they occur.
const alwaysOffered: readonly PromotionPhase[] = ['Running', 'Succeeded', 'Failed'];

export const phaseFilters = (rounds: Round[]): PhaseFilter[] => {
  const counts = rounds.reduce<Partial<Record<PromotionPhase, number>>>((acc, round) => {
    const phase = roundPhase(round);
    acc[phase] = (acc[phase] || 0) + 1;
    return acc;
  }, {});
  return [
    { count: rounds.length },
    ...chipPhases
      .filter((phase) => counts[phase] || alwaysOffered.includes(phase))
      .map((phase) => ({ phase, count: counts[phase] || 0 }))
  ];
};

// freightVersion names the version a piece of Freight carries, for the few
// characters beside its alias. Only Freight whose versioned artifacts -- its
// images, charts and other artifacts -- agree on a single version has one to
// name; anything else is ambiguous and goes unnamed rather than having one of
// its versions picked arbitrarily. Git commits are left out: a commit is
// identified rather than versioned, and counting one would leave most Freight
// ambiguous.
export const freightVersion = (freight?: Freight): string | undefined => {
  const versions = new Set(
    [
      ...(freight?.images || []).map((image) => image.tag),
      ...(freight?.charts || []).map((chart) => chart.version),
      ...(freight?.artifacts || []).map((artifact) => artifact.version)
    ].filter((version): version is string => !!version)
  );
  return versions.size === 1 ? [...versions][0] : undefined;
};
