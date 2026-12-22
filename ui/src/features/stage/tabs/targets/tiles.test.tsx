import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, test } from 'vitest';

import { UpdateStrategyTile } from './tiles';

describe('UpdateStrategyTile', () => {
  test.each([
    { strategy: { maxConcurrent: 10, maxFailures: '5%' }, concurrent: '10', failures: '5%' },
    { strategy: { maxConcurrent: '25%', maxFailures: 2 }, concurrent: '25%', failures: '2' },
    { strategy: { maxConcurrent: 3 }, concurrent: '3', failures: '0' },
    { strategy: { maxFailures: '0%' }, concurrent: 'All', failures: '0%' },
    { strategy: { maxConcurrent: '', maxFailures: 0 }, concurrent: 'All', failures: '0' },
    { strategy: undefined, concurrent: 'All', failures: '0' }
  ])('shows the Stage limits for $strategy', ({ strategy, concurrent, failures }) => {
    const text = renderToStaticMarkup(<UpdateStrategyTile strategy={strategy} />)
      .replace(/<[^>]*>/g, ' ')
      .replace(/\s+/g, ' ')
      .trim();
    expect(text).toBe(`Update strategy ${concurrent} Max concurrent ${failures} Max failures`);
  });
});
