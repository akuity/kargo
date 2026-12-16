import { useMemo } from 'react';

import {
  getPromotionStatusPhase,
  isPromotionPhaseTerminal,
  PromotionStatusPhase
} from '@ui/features/common/promotion-status/utils';
import { Promotion } from '@ui/gen/api/v2/models';

import { getProgressStepIndex } from './utils/promotion';
import { groupPromotionSteps, PromotionTaskGroup } from './utils/promotion-step-groups';

const FIX_PROGRESS_PER_STEP = 2;

export const useGetPromotionProgress = (promotion: Promotion) =>
  useMemo(() => {
    const phase = getPromotionStatusPhase(promotion) || PromotionStatusPhase.PENDING;
    const steps = promotion.spec?.steps ?? [];
    const entries = groupPromotionSteps(steps, promotion.spec?.inflatedTasks);
    const tasks = entries.filter((entry): entry is PromotionTaskGroup => entry.type === 'task');
    const progressStepIndex = getProgressStepIndex(promotion);
    const currentStepIndex = progressStepIndex ?? 0;
    const hasCurrentStep = progressStepIndex !== undefined;
    const running = hasCurrentStep && !isPromotionPhaseTerminal(phase);
    let stepNumber = 0;
    if (phase === PromotionStatusPhase.SUCCEEDED) {
      stepNumber = steps.length;
    } else if (hasCurrentStep) {
      stepNumber = currentStepIndex + 1;
    }

    let stepsCovered = stepNumber;
    if (running) {
      stepsCovered = stepNumber - 1 + 1 / FIX_PROGRESS_PER_STEP;
    }

    let percent = 0;
    if (steps.length) {
      percent = Math.round((stepsCovered / steps.length) * 100);
    }

    return {
      phase,
      tasks,
      running,
      currentStepIndex,
      currentStep: hasCurrentStep ? steps[currentStepIndex] : undefined,
      stepCount: steps.length,
      stepNumber,
      percent,
      currentTask: hasCurrentStep
        ? tasks.find((task) => task.steps.some(({ index }) => index === currentStepIndex))
        : undefined
    };
  }, [promotion]);
