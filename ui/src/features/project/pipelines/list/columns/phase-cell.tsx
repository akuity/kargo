import { isStageControlFlow } from '@ui/features/project/pipelines/nodes/stage-meta-utils';
import { StageNodeStatus } from '@ui/features/project/pipelines/nodes/stage-node-status';
import { Stage } from '@ui/gen/api/v2/models';

// The Stage's status as its node in the graph states it. A control flow
// Stage's node states none, so neither does its row.
export const PhaseCell = ({ stage }: { stage: Stage }) =>
  isStageControlFlow(stage) ? <>-</> : <StageNodeStatus stage={stage} />;
