import { describe, expect, test } from 'vitest';

import { PromotionRollout, Stage } from '@ui/gen/api/v2/models';

import {
  canAbortRollout,
  currentRollout,
  isRolloutAbortRequested,
  isRolloutAborting,
  isNumberedRound,
  isRolloutFinished,
  isStagePromoting,
  latestRolloutsByStage,
  promotedRoundPath,
  recordedRollouts,
  rolloutCompareFn,
  rolloutPath,
  roundIdentity,
  roundMessage,
  roundPath,
  shouldPollRollouts
} from './promotion-rollout';

const rollout = (
  number: number,
  phase?: string,
  partial: Partial<PromotionRollout> = {}
): PromotionRollout =>
  ({
    metadata: { name: `prod.rollout-${number}` },
    number,
    spec: { stage: 'prod', freight: 'abc', targets: [] },
    status: phase ? { phase } : undefined,
    ...partial
  }) as PromotionRollout;

const stage = (name: string, status: Stage['status'] = {}): Stage =>
  ({
    metadata: { namespace: 'my-project', name },
    spec: { targets: {} },
    status
  }) as Stage;

const promoting = { conditions: [{ type: 'Promoting', status: 'True' }] } as Stage['status'];

describe('isNumberedRound()', () => {
  test('a rollout with its number', () => {
    expect(isNumberedRound(rollout(3))).toBe(true);
  });

  test('not a rollout with no number to read it back by', () => {
    expect(isNumberedRound({ spec: { stage: 'prod' } })).toBe(false);
    expect(isNumberedRound(undefined)).toBe(false);
  });
});

describe('roundIdentity()', () => {
  test('a rollout is known by its number, with its name as a hint', () => {
    expect(roundIdentity(rollout(12))).toEqual({
      label: '#12',
      hint: 'prod.rollout-12'
    });
  });

  test('a rollout with no number is known by its name', () => {
    expect(roundIdentity({ metadata: { name: 'prod.01abc.deadbeef' } })).toEqual({
      label: 'prod.01abc.deadbeef'
    });
  });

  test('no round, nothing to call it', () => {
    expect(roundIdentity(undefined)).toEqual({ label: '' });
  });
});

describe('roundMessage()', () => {
  const withMessage = (phase: string, message?: string) =>
    rollout(1, phase, { status: { phase, message } } as Partial<PromotionRollout>);

  test('a rollout that succeeded has nothing to add to its tally', () => {
    expect(roundMessage(withMessage('Succeeded', 'All 3 Promotions succeeded'))).toBeUndefined();
  });

  test.each(['Pending', 'Running', 'Failed', 'Errored', 'Aborted'])(
    'a rollout that is %s says why',
    (phase) => {
      expect(roundMessage(withMessage(phase, 'something to say'))).toBe('something to say');
    }
  );

  test('no message, nothing to show', () => {
    expect(roundMessage(withMessage('Failed'))).toBeUndefined();
    expect(roundMessage(withMessage('Failed', ''))).toBeUndefined();
    expect(roundMessage(undefined)).toBeUndefined();
  });
});

describe('roundPath()', () => {
  test('a rollout is read by its number', () => {
    expect(rolloutPath('my-project', 'prod', 12)).toBe(
      '/project/my-project/stage/prod/promotion-rollout/12'
    );
    expect(roundPath('my-project', 'prod', rollout(12))).toBe(
      '/project/my-project/stage/prod/promotion-rollout/12'
    );
  });

  test('a round with no number has nowhere to lead', () => {
    expect(roundPath('my-project', 'prod', undefined)).toBeUndefined();
    expect(
      roundPath('my-project', 'prod', {
        metadata: { name: 'prod.01abc.deadbeef' },
        spec: { stage: 'prod', freight: 'abc', targets: [] }
      })
    ).toBeUndefined();
  });
});

describe('promotedRoundPath()', () => {
  test('the server created a PromotionRollout', () => {
    expect(
      promotedRoundPath('my-project', 'prod', {
        metadata: { name: 'prod.01abc.deadbeef' },
        number: 5
      })
    ).toBe('/project/my-project/stage/prod/promotion-rollout/5');
  });

  test('nothing to land on', () => {
    expect(promotedRoundPath('my-project', 'prod', undefined)).toBeUndefined();
    expect(promotedRoundPath('my-project', 'prod', {})).toBeUndefined();
    expect(
      promotedRoundPath('my-project', 'prod', { metadata: { name: 'prod.01abc.deadbeef' } })
    ).toBeUndefined();
  });
});

describe('aborting a rollout', () => {
  const abortRequested = {
    metadata: {
      name: 'prod.rollout-1',
      annotations: { 'kargo.akuity.io/abort': '{"action":"terminate","actor":"alice"}' }
    }
  };

  test.each([
    ['Pending', true],
    ['Running', true],
    [undefined, true],
    ['Succeeded', false],
    ['Failed', false],
    ['Errored', false],
    ['Aborted', false]
  ])('a %s rollout can be aborted: %s', (phase, abortable) => {
    expect(canAbortRollout(rollout(1, phase))).toBe(abortable);
  });

  test('a rollout asked to abort cannot be asked again, and is aborting until it ends', () => {
    const running = rollout(1, 'Running', abortRequested);
    expect(canAbortRollout(running)).toBe(false);
    expect(isRolloutAbortRequested(running)).toBe(true);
    expect(isRolloutAborting(running)).toBe(true);

    const aborted = rollout(1, 'Aborted', abortRequested);
    expect(isRolloutAbortRequested(aborted)).toBe(true);
    expect(isRolloutAborting(aborted)).toBe(false);
  });

  test('a rollout no one asked to abort is not aborting', () => {
    const running = rollout(1, 'Running');
    expect(isRolloutAbortRequested(running)).toBe(false);
    expect(isRolloutAborting(running)).toBe(false);
  });

  test('a rollout with no number cannot be addressed to abort', () => {
    const unnumbered: PromotionRollout = { metadata: { name: 'x' }, status: { phase: 'Running' } };
    expect(canAbortRollout(unnumbered)).toBe(false);
  });
});

describe('isRolloutFinished()', () => {
  test.each([
    ['Succeeded', true],
    ['Failed', true],
    ['Errored', true],
    ['Aborted', true],
    ['Pending', false],
    ['Running', false],
    [undefined, false]
  ])('%s -> %s', (phase, finished) => {
    expect(isRolloutFinished(rollout(1, phase))).toBe(finished);
  });

  test('no rollout at all is not finished', () => {
    expect(isRolloutFinished(undefined)).toBe(false);
  });
});

describe('rolloutCompareFn()', () => {
  test('orders newest first, by number', () => {
    const sorted = [rollout(2), rollout(10), rollout(1)].sort(rolloutCompareFn);
    expect(sorted.map((r) => r.number)).toEqual([10, 2, 1]);
  });
});

describe('latestRolloutsByStage()', () => {
  test('no rollouts, no Stages', () => {
    expect(latestRolloutsByStage([])).toEqual({});
  });

  test('keeps the rollout in flight and the newest that finished', () => {
    const running = rollout(4, 'Running');
    const succeeded = rollout(3, 'Succeeded');
    expect(latestRolloutsByStage([rollout(2, 'Failed'), succeeded, running])).toEqual({
      prod: { unfinished: running, finished: succeeded }
    });
  });

  test('a Stage with nothing in flight has only a finished rollout', () => {
    const failed = rollout(2, 'Failed');
    expect(latestRolloutsByStage([rollout(1, 'Succeeded'), failed])).toEqual({
      prod: { finished: failed }
    });
  });

  test('a rollout that has recorded no phase is in flight', () => {
    const fresh = rollout(1);
    expect(latestRolloutsByStage([fresh])).toEqual({ prod: { unfinished: fresh } });
  });

  test('separates the rollouts of a whole Project by Stage', () => {
    const prod = rollout(9, 'Succeeded');
    const staging = rollout(2, 'Running', {
      spec: { stage: 'staging', freight: 'abc', targets: [] }
    });
    expect(latestRolloutsByStage([prod, staging])).toEqual({
      prod: { finished: prod },
      staging: { unfinished: staging }
    });
  });

  test('ignores a rollout that names no Stage', () => {
    expect(latestRolloutsByStage([{ number: 1 }])).toEqual({});
  });

  test('a Stage named for something every object inherits is a Stage like any other', () => {
    const finished = rollout(1, 'Succeeded', {
      spec: { stage: 'constructor', freight: 'abc', targets: [] }
    });
    const byStage = latestRolloutsByStage([finished]);
    expect(byStage.constructor).toEqual({ finished });
    expect(latestRolloutsByStage([]).constructor).toBeUndefined();
    expect(Object).not.toHaveProperty('finished');
  });
});

describe('currentRollout()', () => {
  test('the rollout in flight comes first', () => {
    const running = rollout(4, 'Running');
    expect(currentRollout({ unfinished: running, finished: rollout(3, 'Succeeded') })).toBe(
      running
    );
  });

  test('else the newest that finished', () => {
    const succeeded = rollout(3, 'Succeeded');
    expect(currentRollout({ finished: succeeded })).toBe(succeeded);
  });

  test('else nothing', () => {
    expect(currentRollout({})).toBeUndefined();
    expect(currentRollout(undefined)).toBeUndefined();
  });
});

describe('isStagePromoting()', () => {
  test('reads the Promoting condition', () => {
    expect(isStagePromoting(stage('prod', promoting))).toBe(true);
    expect(
      isStagePromoting(stage('prod', { conditions: [{ type: 'Promoting', status: 'False' }] }))
    ).toBe(false);
    expect(isStagePromoting(stage('prod'))).toBe(false);
    expect(isStagePromoting(undefined)).toBe(false);
  });
});

describe('shouldPollRollouts()', () => {
  test('nothing in flight: the list is left alone', () => {
    expect(shouldPollRollouts([stage('prod')], [rollout(1, 'Succeeded')])).toBe(false);
    expect(shouldPollRollouts([], [])).toBe(false);
  });

  test('a rollout in the list has yet to finish', () => {
    expect(shouldPollRollouts([stage('prod')], [rollout(2, 'Running')])).toBe(true);
    expect(shouldPollRollouts([stage('prod')], [rollout(2, 'Pending')])).toBe(true);
  });

  test('a Stage says it is promoting, though the list shows nothing in flight', () => {
    expect(shouldPollRollouts([stage('prod', promoting)], [rollout(1, 'Succeeded')])).toBe(true);
    expect(shouldPollRollouts([stage('prod', promoting)], [])).toBe(true);
  });
});

describe('recordedRollouts()', () => {
  test('changes when a Stage records another rollout', () => {
    const before = recordedRollouts([
      stage('prod', { lastPromotionRollout: { name: 'prod.rollout-1' } }),
      stage('staging')
    ]);
    const after = recordedRollouts([
      stage('prod', { lastPromotionRollout: { name: 'prod.rollout-2' } }),
      stage('staging')
    ]);
    expect(before).not.toBe(after);
  });

  test('does not depend on the order the Stages come in', () => {
    const prod = stage('prod', { lastPromotionRollout: { name: 'prod.rollout-1' } });
    const staging = stage('staging', { lastPromotionRollout: { name: 'staging.rollout-4' } });
    expect(recordedRollouts([prod, staging])).toBe(recordedRollouts([staging, prod]));
  });

  test('is unmoved by anything else a Stage reports', () => {
    const recorded = { lastPromotionRollout: { name: 'prod.rollout-1' } };
    expect(recordedRollouts([stage('prod', recorded)])).toBe(
      recordedRollouts([stage('prod', { ...recorded, ...promoting })])
    );
  });
});
