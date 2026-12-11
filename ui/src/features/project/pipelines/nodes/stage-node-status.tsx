import { Flex } from 'antd';
import classNames from 'classnames';

import { useStageControllerStatus } from '@ui/features/common/stage-status/use-stage-controller-status';
import { Stage } from '@ui/gen/api/v2/models';

import { useDictionaryContext } from '../context/dictionary-context';

import { AnalysisRunLogsLink } from './analysis-run-logs-link';
import { StageNodePhase } from './stage-node-phase';
import { StageNodeWaiting } from './stage-node-waiting';
import styles from './stage-node.module.less';
import { useStageWaiting } from './use-stage-waiting';

// StageNodeStatus states a Stage's status, as its node in the graph and its
// row in the pipeline list both show it.
//
// A promotion stopped on a step says so here rather than in a tag elsewhere:
// "Promoting" is true but useless once something is waiting on a person, and
// what they need is which thing, with the way to go and deal with it.
//
// The analysis run is how a Stage verifies and the phase is what reports the
// verifying, so its logs belong here too, rather than off with the other
// links.
export const StageNodeStatus = (props: { stage: Stage }) => {
  const dictionaryContext = useDictionaryContext();

  // What, if anything, has stopped this Stage's promotion and is waiting on a
  // person to deal with it.
  const waiting = useStageWaiting(props.stage);

  // A dead controller leaves the promotion it was running recorded on the
  // Stage, parked on a step for good. Status reports it as Failed, and a
  // waiting label should not say otherwise.
  const { isControllerDead } = useStageControllerStatus(props.stage);

  return (
    // the gaps are the stylesheet's: a numeric `gap` here would be written
    // inline and take the rows with it
    <Flex align='center' wrap className={classNames(styles.statusLine, 'min-w-0')}>
      {waiting && !isControllerDead ? (
        <StageNodeWaiting waiting={waiting} />
      ) : (
        <>
          <StageNodePhase stage={props.stage} />

          {dictionaryContext?.hasAnalysisRunLogsUrlTemplate && (
            <AnalysisRunLogsLink stage={props.stage} />
          )}
        </>
      )}
    </Flex>
  );
};
