import { isStageTargetAware } from '@ui/features/project/pipelines/nodes/stage-meta-utils';
import { Stage } from '@ui/gen/api/v2/models';

import { useStageLatestRollouts } from './use-promotion-rollouts';
import { Round, currentRollout } from './utils/promotion-rollout';

// useCurrentRound resolves the round that best describes what a target-aware
// Stage is doing right now. It returns nothing for a classic Stage, which has
// no rounds.
//
// The list it reads is the one the Promotions tab and the pipeline read, under
// the same query key, so they share their fetches.
export const useCurrentRound = (project: string, stage?: Stage): Round | undefined => {
  const { latest } = useStageLatestRollouts(project, stage);
  return isStageTargetAware(stage) ? currentRollout(latest) : undefined;
};
