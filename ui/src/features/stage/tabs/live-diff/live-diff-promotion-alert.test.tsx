import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, test } from 'vitest';

import { getGetStageLiveDiffQueryKey } from '@ui/gen/api/v2/core/core';
import type { GetStageLiveDiffResponse, Stage } from '@ui/gen/api/v2/models';

import { LiveDiffPromotionAlert } from './live-diff-promotion-alert';

const stage = { metadata: { namespace: 'guestbook', name: 'test' } } as Stage;

// The alert as text, the way it reads: tags gone.
const render = (response?: GetStageLiveDiffResponse) => {
  const queryClient = new QueryClient();
  if (response) {
    queryClient.setQueryData(getGetStageLiveDiffQueryKey('guestbook', 'test'), {
      data: response,
      status: 200
    });
  }
  return renderToStaticMarkup(
    <QueryClientProvider client={queryClient}>
      <LiveDiffPromotionAlert stage={stage} onViewDiff={() => {}} />
    </QueryClientProvider>
  ).replace(/<[^>]*>/g, '');
};

describe('LiveDiffPromotionAlert', () => {
  test('says it is comparing until the result is in', () => {
    expect(render()).toContain('Comparing test with its current Freight');
  });

  test('says nothing for a Stage that was never promoted to', () => {
    expect(render({ applications: [], summary: { total: 0 } })).toBe('');
  });

  test('says nothing for a Stage that promotes no Argo CD Applications', () => {
    expect(render({ freight: 'f1', applications: [], summary: { total: 0 } })).toBe('');
  });

  test('confirms a Stage that matches its current Freight', () => {
    const text = render({
      freight: 'f1',
      applications: [{ name: 'app', resources: [{ name: 'a', status: 'Synced' }] }],
      summary: { total: 1, synced: 1, drifted: 0, missing: 0 }
    });
    expect(text).toContain('test matches its current Freight');
    expect(text).toContain('all 1 resources are in sync');
  });

  test('warns about drift before promoting', () => {
    const text = render({
      freight: 'f1',
      applications: [
        {
          name: 'app',
          resources: [
            { name: 'a', status: 'Drifted' },
            { name: 'b', status: 'Drifted' },
            { name: 'c', status: 'Missing' }
          ]
        }
      ],
      summary: { total: 3, synced: 0, drifted: 2, missing: 1 }
    });
    expect(text).toContain('test has drifted from its current Freight');
    expect(text).toContain('2 drifted');
    expect(text).toContain('1 missing');
    expect(text).toContain('View differences');
  });

  test('reports Applications that could not be compared', () => {
    const text = render({
      freight: 'f1',
      applications: [{ name: 'app', error: 'destination cluster is not supported' }],
      summary: { total: 0 }
    });
    expect(text).toContain('test could not be fully compared with its current Freight');
    expect(text).not.toContain('drifted');
    expect(text).toContain('1 Application not compared');
    expect(text).toContain('app: destination cluster is not supported');
  });

  test('explains why a Stage was not compared', () => {
    const text = render({
      promotion: 'p2',
      reason: 'The last Promotion, p2, did not succeed (Failed).',
      applications: [],
      summary: { total: 0 }
    });
    expect(text).toContain('test was not compared with its live state');
    expect(text).toContain('did not succeed (Failed)');
  });
});
