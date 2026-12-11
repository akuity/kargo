import { useMemo } from 'react';

import {
  getPromotionDirectiveStepStatus,
  PromotionDirectiveStepStatus
} from '@ui/features/common/promotion-directive-step-status/utils';
import {
  getPromotionStatusPhase,
  PromotionStatusPhase
} from '@ui/features/common/promotion-status/utils';
import { Promotion } from '@ui/gen/api/v2/models';

import { getProgressStepIndex } from './utils/promotion';
import { groupPromotionSteps, PromotionTaskGroup } from './utils/promotion-step-groups';

export const useGetPromotionProgress = (promotion: Promotion) =>
  useMemo(() => {
    const phase = getPromotionStatusPhase(promotion) || PromotionStatusPhase.PENDING;
    const steps = promotion.spec?.steps ?? [];
    const entries = groupPromotionSteps(steps, promotion.spec?.inflatedTasks);
    const tasks = entries.filter((entry): entry is PromotionTaskGroup => entry.type === 'task');
    const statuses = steps.map((_, index) =>
      getPromotionDirectiveStepStatus(index, promotion.status)
    );
    // Once a step has failed, the backend skips every later step without an
    // `if`, so those are not done. A step skipped by its own `if` is.
    const firstFailure = statuses.findIndex(
      (status, index) =>
        status === PromotionDirectiveStepStatus.FAILED &&
        !promotion.status?.stepExecutionMetadata?.[index]?.continueOnError
    );
    const progressStepIndex = getProgressStepIndex(promotion);
    const currentStepIndex = progressStepIndex ?? 0;
    const hasCurrentStep = progressStepIndex !== undefined;

    return {
      phase,
      tasks,
      currentStepIndex,
      currentStep: hasCurrentStep ? steps[currentStepIndex] : undefined,
      stepCount: steps.length,
      doneStepCount: statuses.filter(
        (status, index) =>
          status === PromotionDirectiveStepStatus.SUCCESS ||
          (status === PromotionDirectiveStepStatus.SKIPPED &&
            (firstFailure === -1 || index < firstFailure))
      ).length,
      currentTask: hasCurrentStep
        ? tasks.find((task) => task.steps.some(({ index }) => index === currentStepIndex))
        : undefined
    };
  }, [promotion]);
