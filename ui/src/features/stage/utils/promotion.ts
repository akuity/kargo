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

// getProgressStepIndex is the step a Promotion's progress points at: the one
// running while it runs, and the one that stopped it once it has failed,
// errored or been aborted. A pending or succeeded Promotion points at none.
export const getProgressStepIndex = (promotion: Promotion): number | undefined => {
  const phase = getPromotionStatusPhase(promotion) || PromotionStatusPhase.PENDING;

  if (phase === PromotionStatusPhase.PENDING || phase === PromotionStatusPhase.SUCCEEDED) {
    return undefined;
  }

  if (!isPromotionPhaseTerminal(phase)) {
    return promotion.status?.currentStep ?? 0;
  }

  // An abort lands while the Promotion runs, so currentStep is the step it
  // stopped in. The step need not be marked Aborted: one waiting to retry
  // after an error keeps its Errored status. None stopped it when the abort
  // came before any step started.
  if (phase === PromotionStatusPhase.ABORTED) {
    const current = promotion.status?.currentStep ?? 0;

    return promotion.status?.stepExecutionMetadata?.[current]?.startedAt ? current : undefined;
  }

  // currentStep is no use here: after a failure the backend runs on through
  // the remaining steps, skipping them, and leaves currentStep on the last.
  // The backend takes the phase from the first step to end in it, passing
  // over steps that continue on error. None did when the Promotion stopped
  // before any step ran.
  const index = (promotion.status?.stepExecutionMetadata ?? []).findIndex(
    (meta, i) => meta.status === phase && !promotion.spec?.steps?.[i]?.continueOnError
  );

  return index === -1 ? undefined : index;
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
