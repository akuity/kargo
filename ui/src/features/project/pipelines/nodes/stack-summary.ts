import {
  HealthStatus,
  healthStatusToEnum,
  healthTone
} from '@ui/features/common/health-status/utils';
import { getStagePhase, phaseTone, StagePhase } from '@ui/features/common/stage-status/utils';
import { Tone } from '@ui/features/common/status-tone';
import { Stage } from '@ui/gen/api/v2/models';

import { isStageControlFlow } from './stage-meta-utils';

// SummaryPart is how many of a stack's Stages share one status, and how it is
// stated.
export type SummaryPart = { label: string; count: number; tone: Tone };

// The tones from worst to best, which the parts are stated in, so what wants a
// look comes first, and is the last to be cut short when they do not fit.
const toneOrder: Tone[] = ['error', 'warning', 'processing', 'success', 'muted'];

// countInOrder gives each key that any of keys is a part, counting how many
// are, worst first. Keys of the same tone keep their order.
const countInOrder = <K extends string>(
  order: K[],
  keys: K[],
  describe: (key: K) => Omit<SummaryPart, 'count'>
): SummaryPart[] =>
  order
    .map((key) => ({ ...describe(key), count: keys.filter((k) => k === key).length }))
    .filter((part) => part.count > 0)
    .sort((a, b) => toneOrder.indexOf(a.tone) - toneOrder.indexOf(b.tone));

// stated is the Stages whose nodes state a status and health at all, which a
// control flow Stage's does not.
const stated = (stages: Stage[]) => stages.filter((stage) => !isStageControlFlow(stage));

// summarizeStatus counts Stages by the status their nodes state, worst first.
// A Stage stating none, which its node shows as a dash, counts as "no status".
export const summarizeStatus = (
  stages: Stage[],
  isControllerDead: (stage: Stage) => boolean
): SummaryPart[] =>
  countInOrder(
    Object.keys(phaseTone) as StagePhase[],
    stated(stages).map((stage) => getStagePhase(stage, isControllerDead(stage))),
    (phase) => ({
      label: phase === 'Unknown' ? 'no status' : phase.toLowerCase(),
      tone: phaseTone[phase]
    })
  );

// summarizeHealth counts Stages by the health their nodes state, worst first.
// A Stage reporting none, which its node shows as a dash, counts as "no
// health".
export const summarizeHealth = (stages: Stage[]): SummaryPart[] =>
  countInOrder(
    Object.values(HealthStatus),
    stated(stages).map((stage) => healthStatusToEnum(stage?.status?.health?.status)),
    (status) => ({
      label: status === HealthStatus.UNDEFINED ? 'no health' : status.toLowerCase(),
      tone: healthTone(status)
    })
  );
