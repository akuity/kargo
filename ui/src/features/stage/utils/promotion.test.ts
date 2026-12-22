// @ts-nocheck cannot use class as "new Promotion" because they are being deprecated in new protobuf version, using those would mean tech debt

import { describe, expect, test } from 'vitest';

import {
  getProgressStepIndex,
  getPromotionDurationMs,
  getPromotionStartedAt,
  objectToYAML,
  promotionCompareFn
} from './promotion';

test('promotionCompareFn', () => {
  expect(
    promotionCompareFn(
      {
        metadata: { creationTimestamp: '2000-01-01T01:01:01Z' }
      },
      {
        metadata: { creationTimestamp: '2000-01-01T01:01:02Z' }
      }
    )
  ).toBe(1);

  expect(
    promotionCompareFn(
      {
        metadata: { creationTimestamp: '2000-01-01T01:01:02Z' }
      },
      {
        metadata: { creationTimestamp: '2000-01-01T01:01:01Z' }
      }
    )
  ).toBe(-1);

  expect(
    promotionCompareFn(
      {
        metadata: {
          creationTimestamp: '2000-01-01T01:01:01Z',
          name: 'a'
        }
      },
      {
        metadata: {
          creationTimestamp: '2000-01-01T01:01:01Z',
          name: 'b'
        }
      }
    )
  ).toBe(-1);

  expect(
    promotionCompareFn(
      {
        metadata: {
          creationTimestamp: '2000-01-01T01:01:01Z',
          name: 'b'
        }
      },
      {
        metadata: {
          creationTimestamp: '2000-01-01T01:01:01Z',
          name: 'a'
        }
      }
    )
  ).toBe(1);

  expect(
    [
      {
        metadata: { creationTimestamp: '2000-01-01T01:01:01Z' },
        name: 10
      },
      {
        metadata: { creationTimestamp: '2000-01-01T01:01:02Z' },
        name: 1
      },
      {
        metadata: { creationTimestamp: '2000-01-01T01:01:04Z' },
        name: 2
      },
      {
        metadata: { creationTimestamp: '2000-01-01T01:01:03Z' },
        name: 100
      }
    ]
      .sort(promotionCompareFn)
      .map((p) => p.name)
  ).toStrictEqual([2, 100, 1, 10]);

  expect(
    [
      {
        metadata: { creationTimestamp: '2000-01-01T01:01:01Z' },
        name: 'a'
      },
      {
        metadata: { creationTimestamp: '2000-01-01T01:01:01Z' },
        name: 'b'
      },
      {
        metadata: { creationTimestamp: '2000-01-01T01:01:04Z' },
        name: 'c'
      },
      {
        metadata: { creationTimestamp: '2000-01-01T01:01:03Z' },
        name: 'd'
      }
    ]
      .sort(promotionCompareFn)
      .map((p) => p.name)
  ).toStrictEqual(['c', 'd', 'a', 'b']);
});

describe('objectToYAML', () => {
  test('returns an empty string when there is no value', () => {
    expect(objectToYAML(undefined)).toBe('');
  });

  test('renders multi-line string values with real line breaks', () => {
    const output = {
      plan: 'line one\nline two\nline three'
    };

    const result = objectToYAML(output);

    // block scalar, not an escaped single line
    expect(result).not.toContain('\\n');
    expect(result).toContain('plan: |-');
    expect(result).toContain('  line one\n  line two\n  line three');
  });

  test('does not fold long single lines', () => {
    const longLine = 'a'.repeat(200);

    expect(objectToYAML({ value: longLine })).toBe(`value: ${longLine}\n`);
  });

  test('preserves scalar values', () => {
    expect(objectToYAML({ commit: 'abc123', count: 3 })).toBe('commit: abc123\ncount: 3\n');
  });
});

describe('getPromotionStartedAt', () => {
  test('returns undefined when no step has started', () => {
    expect(getPromotionStartedAt(undefined)).toBeUndefined();
    expect(getPromotionStartedAt({ status: { stepExecutionMetadata: [] } })).toBeUndefined();
    expect(
      getPromotionStartedAt({ status: { stepExecutionMetadata: [{ status: 'Skipped' }] } })
    ).toBeUndefined();
  });

  test('returns the first step start time', () => {
    expect(
      getPromotionStartedAt({
        status: {
          stepExecutionMetadata: [
            { status: 'Succeeded', startedAt: '2000-01-01T01:01:01Z' },
            { status: 'Running', startedAt: '2000-01-01T01:01:02Z' }
          ]
        }
      })
    ).toBe('2000-01-01T01:01:01Z');
  });

  test('skips steps that never started', () => {
    expect(
      getPromotionStartedAt({
        status: {
          stepExecutionMetadata: [
            { status: 'Skipped' },
            { status: 'Running', startedAt: '2000-01-01T01:01:02Z' }
          ]
        }
      })
    ).toBe('2000-01-01T01:01:02Z');
  });
});

describe('getProgressStepIndex', () => {
  const steps = [{ uses: 'a' }, { uses: 'b' }, { uses: 'c' }];

  test.each([
    {
      name: 'a pending Promotion points at no step',
      promotion: { spec: { steps }, status: { phase: 'Pending' } },
      expected: undefined
    },
    {
      name: 'a Promotion with no phase yet points at no step',
      promotion: { spec: { steps } },
      expected: undefined
    },
    {
      name: 'a running Promotion points at its current step',
      promotion: { spec: { steps }, status: { phase: 'Running', currentStep: 1 } },
      expected: 1
    },
    {
      name: 'a running Promotion without a current step points at the first',
      promotion: { spec: { steps }, status: { phase: 'Running' } },
      expected: 0
    },
    ...['Succeeded', 'Failed', 'Errored', 'Aborted'].map((phase) => ({
      name: `a ${phase.toLowerCase()} Promotion points at no step`,
      promotion: { spec: { steps }, status: { phase, currentStep: 1 } },
      expected: undefined
    }))
  ])('$name', ({ promotion, expected }) => {
    expect(getProgressStepIndex(promotion)).toBe(expected);
  });
});

describe('getPromotionDurationMs', () => {
  test.each([
    {
      name: 'spans the first started step to the Promotion finishing',
      promotion: {
        status: {
          finishedAt: '2026-01-01T00:02:30Z',
          stepExecutionMetadata: [
            { status: 'Skipped' },
            { status: 'Succeeded', startedAt: '2026-01-01T00:00:10Z' }
          ]
        }
      },
      expected: 140_000
    },
    {
      name: 'is unknown while the Promotion has not finished',
      promotion: {
        status: { stepExecutionMetadata: [{ startedAt: '2026-01-01T00:00:00Z' }] }
      },
      expected: undefined
    },
    {
      name: 'is unknown when no step started',
      promotion: { status: { finishedAt: '2026-01-01T00:00:00Z' } },
      expected: undefined
    },
    {
      name: 'is unknown when it would be negative',
      promotion: {
        status: {
          finishedAt: '2026-01-01T00:00:00Z',
          stepExecutionMetadata: [{ startedAt: '2026-01-01T00:00:05Z' }]
        }
      },
      expected: undefined
    }
  ])('$name', ({ promotion, expected }) => {
    expect(getPromotionDurationMs(promotion)).toBe(expected);
  });
});
