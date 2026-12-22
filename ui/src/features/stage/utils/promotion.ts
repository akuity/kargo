// action, reaction and behaviour of everything related to promotion

import yaml from 'yaml';

import {
  getPromotionStatusPhase,
  isPromotionPhaseTerminal,
  PromotionStatusPhase
} from '@ui/features/common/promotion-status/utils';
import { Promotion } from '@ui/gen/api/v2/models';
import { parseDate } from '@ui/utils/dates';

export const canAbortPromotion = (promotion: Promotion) =>
  !isPromotionPhaseTerminal(getPromotionStatusPhase(promotion));

// API annotates promotion metadata to let controller abort promotion
export const hasAbortRequest = (promotion: Promotion) => {
  const abortAnnotation =
    promotion.metadata?.annotations?.[
      // as this hard-coded annotation/labels increase, put it all at one place
      'kargo.akuity.io/abort'
    ];

  return !!abortAnnotation;
};

export const promotionCompareFn = (
  promotion1: Partial<Promotion>,
  promotion2: Partial<Promotion>
) => {
  const promo1Date = parseDate(promotion1.metadata?.creationTimestamp);
  const promo2Date = parseDate(promotion2.metadata?.creationTimestamp);

  if (promo1Date && promo2Date) {
    // latest promotion should have lower index in array

    if (promo2Date < promo1Date) {
      return -1;
    }

    if (promo1Date < promo2Date) {
      return 1;
    }
  }

  // doesn't matter that much... this is to keep UI in the same state on refresh because dates are in second precision and the promotion that happened in same seconds needs ordering
  return (promotion1?.metadata?.name || 0) < (promotion2?.metadata?.name || 0) ? -1 : 1;
};

export const getPromotionStartedAt = (promotion?: Promotion) =>
  promotion?.status?.stepExecutionMetadata?.find((meta) => meta?.startedAt)?.startedAt;

export const getPromotionDurationMs = (promotion?: Promotion): number | undefined => {
  const startedAt = parseDate(getPromotionStartedAt(promotion));
  const finishedAt = parseDate(promotion?.status?.finishedAt);

  if (!startedAt || !finishedAt || finishedAt < startedAt) {
    return undefined;
  }

  return finishedAt.getTime() - startedAt.getTime();
};

// getProgressStepIndex is the step a running Promotion is executing. A
// Promotion that is pending or has finished points at none.
export const getProgressStepIndex = (promotion: Promotion): number | undefined => {
  const phase = getPromotionStatusPhase(promotion) || PromotionStatusPhase.PENDING;

  if (phase === PromotionStatusPhase.PENDING || isPromotionPhaseTerminal(phase)) {
    return undefined;
  }

  return promotion.status?.currentStep ?? 0;
};

export const getPromotionOutputsByStepAlias = (promotion?: Promotion) => {
  return (promotion?.status?.state || {}) as Record<string, object>;
};

// Renders a value (a promotion step's output or config) as YAML so that
// multi-line string values (e.g. Terraform plan output) are displayed with real
// line breaks instead of a single escaped JSON line. lineWidth: 0 disables line
// folding so long lines are preserved verbatim.
export const objectToYAML = (value?: object): string =>
  value ? yaml.stringify(value, { lineWidth: 0 }) : '';
