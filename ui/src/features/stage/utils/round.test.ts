import { describe, expect, test } from 'vitest';

import { Round } from './promotion-rollout';
import {
  isRoundAwaitingStage,
  isRoundFailed,
  isRoundRetryable,
  roundBlock,
  targetRows
} from './round';

const round = (partial: Partial<Round>): Round => ({
  spec: { stage: 'prod', freight: 'abc', targets: [] },
  ...partial
});

describe('isRoundFailed()', () => {
  test.each([
    ['Failed', true],
    ['Errored', true],
    ['Aborted', true],
    ['Succeeded', false],
    ['Pending', false],
    ['Running', false],
    [undefined, false]
  ])('%s -> %s', (phase, failed) => {
    expect(isRoundFailed(phase)).toBe(failed);
  });
});

describe('isRoundRetryable()', () => {
  test.each([
    ['Failed', 0, true],
    ['Errored', 0, true],
    // A round someone cancelled is as worth another go as one that broke.
    ['Aborted', 0, true],
    // Every Target made it: nothing to retry.
    ['Succeeded', 0, false],
    // Succeeded within its tolerance for failure, leaving Targets behind.
    ['Succeeded', 2, true],
    // Not finished, however its Targets are doing so far.
    ['Pending', 0, false],
    ['Running', 2, false],
    [undefined, 0, false]
  ])('%s with %i unsuccessful Targets -> %s', (phase, unsuccessful, retryable) => {
    expect(isRoundRetryable(phase, unsuccessful)).toBe(retryable);
  });
});

describe('targetRows()', () => {
  test('returns a bare row per named Target with no status yet', () => {
    expect(
      targetRows(
        round({
          spec: { stage: 'prod', freight: 'abc', targets: [{ name: 'east' }, { name: 'west' }] }
        })
      )
    ).toEqual([{ name: 'east' }, { name: 'west' }]);
  });

  test('merges status entries onto the named Targets', () => {
    expect(
      targetRows(
        round({
          spec: { stage: 'prod', freight: 'abc', targets: [{ name: 'east' }, { name: 'west' }] },
          status: {
            targets: [{ name: 'east', promotion: 'prod.east.01aaa.1111', phase: 'Running' }]
          }
        })
      )
    ).toEqual([
      { name: 'east', promotion: 'prod.east.01aaa.1111', phase: 'Running' },
      { name: 'west' }
    ]);
  });

  // The status can reference a Target the (stale, cached) spec does not name.
  test('includes status entries for Targets the spec does not name', () => {
    expect(
      targetRows(
        round({
          spec: { stage: 'prod', freight: 'abc', targets: [{ name: 'east' }] },
          status: {
            targets: [{ name: 'south', promotion: 'prod.south.01aaa.1111', phase: 'Pending' }]
          }
        })
      )
    ).toEqual([
      { name: 'east' },
      { name: 'south', promotion: 'prod.south.01aaa.1111', phase: 'Pending' }
    ]);
  });

  test('returns no rows for a round naming no Targets', () => {
    expect(targetRows(round({}))).toEqual([]);
    expect(targetRows(undefined)).toEqual([]);
  });
});

describe('roundBlock()', () => {
  const blocked = (reason: string, message: string) =>
    round({
      status: {
        conditions: [
          {
            type: 'Ready',
            status: 'False',
            reason,
            message,
            lastTransitionTime: '2026-08-13T00:00:00Z'
          }
        ]
      }
    });

  test('passes the reason through under a general heading', () => {
    const block = roundBlock(blocked('TargetsMissing', 'Target us-east-1 not found'));
    expect(block?.title).toBe('Promotion to this Stage cannot progress');
    expect(block?.description).toBe('Target us-east-1 not found');
  });

  test('a round waiting for its Stage to let it start is not blocked', () => {
    // Its Ready condition is False for as long as it waits, with a message,
    // which is all it would take to be read as a round that cannot progress.
    const waiting = blocked(
      'AwaitingStage',
      'Waiting for Stage "prod" to let this PromotionRollout start'
    );
    expect(roundBlock(waiting)).toBeUndefined();
  });

  test('is not a block once the round has fanned out, even with failed children', () => {
    const failedRound = blocked('PromotionsFailed', '1 of 3 Promotions did not succeed');
    failedRound.status = {
      ...failedRound.status,
      phase: 'Errored',
      summary: { succeeded: 2, errored: 1 },
      targets: [{ name: 'eu', promotion: 'p', phase: 'Errored' }]
    };
    expect(roundBlock(failedRound)).toBeUndefined();
  });

  test('is undefined when the round is not blocked', () => {
    expect(roundBlock(undefined)).toBeUndefined();
    expect(roundBlock(round({}))).toBeUndefined();
    expect(
      roundBlock(
        round({
          status: {
            conditions: [
              { type: 'Ready', status: 'True', lastTransitionTime: '2026-08-13T00:00:00Z' }
            ]
          }
        })
      )
    ).toBeUndefined();
  });
});

describe('isRoundAwaitingStage()', () => {
  const ready = (status: string, reason: string) => [
    { type: 'Ready', status, reason, message: 'm', lastTransitionTime: '2026-11-20T00:00:00Z' }
  ];

  test('reads the reason its Ready condition is False for', () => {
    expect(
      isRoundAwaitingStage(round({ status: { conditions: ready('False', 'AwaitingStage') } }))
    ).toBe(true);
  });

  test('any other reason is not a wait for the Stage', () => {
    expect(
      isRoundAwaitingStage(round({ status: { conditions: ready('False', 'TargetsMissing') } }))
    ).toBe(false);
    expect(
      isRoundAwaitingStage(round({ status: { conditions: ready('True', 'AwaitingStage') } }))
    ).toBe(false);
    expect(isRoundAwaitingStage(round({}))).toBe(false);
    expect(isRoundAwaitingStage(undefined)).toBe(false);
  });

  test('a round that has attempted a Target is no longer waiting', () => {
    expect(
      isRoundAwaitingStage(
        round({
          status: {
            conditions: ready('False', 'AwaitingStage'),
            targets: [{ name: 'eu', promotion: 'p' }]
          }
        })
      )
    ).toBe(false);
  });
});
