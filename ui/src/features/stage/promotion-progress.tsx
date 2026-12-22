import { faHourglassHalf } from '@fortawesome/free-solid-svg-icons';
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome';
import { Button, Card, Flex, Progress, Tag, theme, Typography } from 'antd';
import classNames from 'classnames';
import { ReactNode } from 'react';

import { getPromotionDirectiveStepStatus } from '@ui/features/common/promotion-directive-step-status/utils';
import {
  isPromotionPhaseTerminal,
  PromotionStatusPhase
} from '@ui/features/common/promotion-status/utils';
import { Promotion } from '@ui/gen/api/v2/models';

import { ExecutionDuration } from './promotion-step-duration';
import { StepStatusIcon } from './promotion-step-status-icon';
import { TaskVarTags } from './promotion-task-var-tags';
import { useGetPromotionProgress } from './use-get-promotion-progress';
import { getPromotionStartedAt } from './utils/promotion';
import {
  getEffectiveVars,
  getStepKey,
  getTaskGroupName,
  getUserStepAlias
} from './utils/promotion-step-groups';

export const PromotionProgress = ({
  promotion,
  onCurrentStepClick,
  extra
}: {
  promotion: Promotion;
  onCurrentStepClick?: (key: string) => void;
  extra?: ReactNode;
}) => {
  const { phase, tasks, currentStep, currentStepIndex, currentTask, stepCount, percent } =
    useGetPromotionProgress(promotion);
  const currentAlias = getUserStepAlias(currentStep?.as);
  const { token } = theme.useToken();

  if (isPromotionPhaseTerminal(phase)) {
    return null;
  }

  const pending = phase === PromotionStatusPhase.PENDING;

  return (
    <Card
      size='small'
      // On light, the steps' fill; ! beats antd's card background.
      className={classNames(
        'mb-5',
        '!bg-[color:var(--kargo-color-fill-alter)]',
        'dark:!bg-[color:var(--kargo-color-bg-container)]'
      )}
    >
      <Flex vertical gap={8}>
        {extra && (
          <Flex align='center' gap={8}>
            {extra}
          </Flex>
        )}

        {pending ? (
          <Progress
            percent={100}
            status='active'
            strokeColor={token.colorFillSecondary}
            showInfo={false}
          />
        ) : (
          <Progress percent={percent} showInfo={false} />
        )}

        <Flex align='center' gap={8} wrap>
          {pending && (
            <Typography.Text type='secondary'>
              <FontAwesomeIcon icon={faHourglassHalf} className='mr-2' />
              Queued, waiting for earlier Promotions to this Stage to finish
            </Typography.Text>
          )}
          {currentStep && (
            <>
              <StepStatusIcon
                status={getPromotionDirectiveStepStatus(currentStepIndex, promotion.status)}
              />
              <Button
                type='link'
                size='small'
                className='!p-0'
                disabled={!onCurrentStepClick}
                onClick={() =>
                  onCurrentStepClick?.(
                    currentTask?.key ?? getStepKey(currentStep, currentStepIndex)
                  )
                }
              >
                <Typography.Text strong code>
                  {currentStep.uses}
                </Typography.Text>
              </Button>
              {currentAlias && (
                <Tag color='blue' className='text-xs'>
                  {currentAlias}
                </Tag>
              )}
              {currentTask && (
                <Typography.Text strong>in {getTaskGroupName(currentTask)}</Typography.Text>
              )}
              <Typography.Text type='secondary' className='text-xs'>
                {currentTask
                  ? `Task ${tasks.indexOf(currentTask) + 1} of ${tasks.length} · step ${currentTask.steps.findIndex(({ index }) => index === currentStepIndex) + 1} of ${currentTask.steps.length}`
                  : `Step ${currentStepIndex + 1} of ${stepCount}`}
              </Typography.Text>
              <TaskVarTags vars={getEffectiveVars(currentTask?.inflatedTask.vars)} />
            </>
          )}
          <ExecutionDuration meta={{ startedAt: getPromotionStartedAt(promotion) }} progressing />
        </Flex>
      </Flex>
    </Card>
  );
};
