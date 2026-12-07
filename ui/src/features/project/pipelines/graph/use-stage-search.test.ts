import { describe, expect, it } from 'vitest';

import { Stage } from '@ui/gen/api/v2/models';

import { stageIndexer } from './node-indexer';
import { matchStageIndices } from './use-stage-search';

const stage = (name: string): Stage =>
  ({ metadata: { name, namespace: 'demo' } }) as unknown as Stage;

describe('matchStageIndices', () => {
  const stages = [stage('dev'), stage('prod-eu'), stage('prod-us'), stage('qa')];

  it('matches nothing for an empty query', () => {
    expect(matchStageIndices(stages, '')).toEqual(new Set());
  });

  it('matches nothing when no name contains the query', () => {
    expect(matchStageIndices(stages, 'staging')).toEqual(new Set());
  });

  it('matches every Stage whose name contains the query', () => {
    expect(matchStageIndices(stages, 'prod')).toEqual(
      new Set([stageIndexer.index(stages[1]), stageIndexer.index(stages[2])])
    );
  });

  it('matches case-insensitively', () => {
    expect(matchStageIndices(stages, 'QA')).toEqual(new Set([stageIndexer.index(stages[3])]));
  });

  it('skips a Stage without a name', () => {
    expect(matchStageIndices([{} as Stage], 'a')).toEqual(new Set());
  });
});
