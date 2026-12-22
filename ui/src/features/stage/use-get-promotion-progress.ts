import { useMemo } from 'react';

import {
  getPromotionStatusPhase,
  PromotionStatusPhase
} from '@ui/features/common/promotion-status/utils';
import { Promotion } from '@ui/gen/api/v2/models';

import { getProgressStepIndex } from './utils/promotion';
import { groupPromotionSteps, PromotionTaskGroup } from './utils/promotion-step-groups';

const RUNNING_STEP_SHARE = 0.5;

export const useGetPromotionProgress = (promotion: Promotion) =>
  useMemo(() => {
    const phase = getPromotionStatusPhase(promotion) || PromotionStatusPhase.PENDING;
    const steps = promotion.spec?.steps ?? [];
    const entries = groupPromotionSteps(steps, promotion.spec?.inflatedTasks);
    const tasks = entries.filter((entry): entry is PromotionTaskGroup => entry.type === 'task');
    const progressStepIndex = getProgressStepIndex(promotion);
    const currentStepIndex = progressStepIndex ?? 0;
    const hasCurrentStep = progressStepIndex !== undefined;
    let percent = 0;
    if (hasCurrentStep && steps.length) {
      percent = Math.round(((currentStepIndex + RUNNING_STEP_SHARE) / steps.length) * 100);
    }

    return {
      phase,
      tasks,
      currentStepIndex,
      currentStep: hasCurrentStep ? steps[currentStepIndex] : undefined,
      stepCount: steps.length,
      percent,
      currentTask: hasCurrentStep
        ? tasks.find((task) => task.steps.some(({ index }) => index === currentStepIndex))
        : undefined
    };
  }, [promotion]);
