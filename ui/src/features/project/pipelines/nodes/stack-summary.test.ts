import { describe, expect, test } from 'vitest';

import { Stage } from '@ui/gen/api/v2/models';

import { summarizeHealth, summarizeStatus } from './stack-summary';

// stage is a Stage that promotes by a step, so its node states its status and
// health; controlFlow is one that has no steps, so its node states neither.
const stage = (name: string, status: Stage['status']) =>
  ({
    metadata: { name },
    spec: { promotionTemplate: { spec: { steps: [{ uses: 'git-clone' }] } } },
    status
  }) as Stage;

const controlFlow = (name: string, status: Stage['status']) =>
  ({ metadata: { name }, status }) as Stage;

const ready = (name: string, isReady: boolean) =>
  stage(name, { conditions: [{ type: 'Ready', status: isReady ? 'True' : 'False' }] });

const withHealth = (name: string, status?: string) =>
  stage(name, status ? { health: { status } } : {});

describe('summarizeStatus', () => {
  test('counts the Stages by status, worst first', () => {
    const stages = [
      ready('a', true),
      stage('b', { conditions: [{ type: 'Promoting', status: 'True' }] }),
      ready('c', false),
      ready('d', true),
      stage('e', {})
    ];

    expect(summarizeStatus(stages, () => false)).toEqual([
      { label: 'failed', count: 1, tone: 'error' },
      { label: 'promoting', count: 1, tone: 'processing' },
      { label: 'ready', count: 2, tone: 'success' },
      { label: 'no status', count: 1, tone: 'muted' }
    ]);
  });

  test('counts a Stage whose controller is dead as failed', () => {
    const stages = [ready('a', true), ready('b', true)];

    expect(summarizeStatus(stages, (s) => s.metadata?.name === 'b')).toEqual([
      { label: 'failed', count: 1, tone: 'error' },
      { label: 'ready', count: 1, tone: 'success' }
    ]);
  });

  test('leaves out control flow Stages', () => {
    const stages = [
      ready('a', true),
      controlFlow('b', { conditions: [{ type: 'Ready', status: 'True' }] }),
      controlFlow('c', {})
    ];

    expect(summarizeStatus(stages, () => false)).toEqual([
      { label: 'ready', count: 1, tone: 'success' }
    ]);
  });
});

describe('summarizeHealth', () => {
  test('counts the Stages by health, worst first', () => {
    const stages = [
      withHealth('a', 'Healthy'),
      withHealth('b', 'Progressing'),
      withHealth('c', 'Healthy'),
      withHealth('d', 'Unknown'),
      withHealth('e', 'Unhealthy'),
      withHealth('f')
    ];

    expect(summarizeHealth(stages)).toEqual([
      { label: 'unhealthy', count: 1, tone: 'error' },
      { label: 'unknown', count: 1, tone: 'warning' },
      { label: 'progressing', count: 1, tone: 'processing' },
      { label: 'healthy', count: 2, tone: 'success' },
      { label: 'no health', count: 1, tone: 'muted' }
    ]);
  });

  test('leaves out control flow Stages', () => {
    const stages = [withHealth('a', 'Healthy'), controlFlow('b', {})];

    expect(summarizeHealth(stages)).toEqual([{ label: 'healthy', count: 1, tone: 'success' }]);
  });
});
