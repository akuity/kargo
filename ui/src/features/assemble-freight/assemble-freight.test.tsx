import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { MemoryRouter } from 'react-router-dom';
import { describe, expect, test } from 'vitest';

import { WarehouseExpanded } from '@ui/extend/types';

import { AssembleFreight } from './assemble-freight';

const warehouse = {
  metadata: { name: 'my-warehouse', namespace: 'my-project' },
  spec: { subscriptions: [] },
  status: {
    discoveredArtifacts: {
      images: [
        {
          repoURL: 'https://index.docker.io/v2/library/nginx',
          subscriptionName: 'nginx',
          references: [
            {
              tag: '1.27.0',
              digest: 'sha256:abc123',
              createdAt: '2026-01-01T00:00:00Z'
            }
          ]
        }
      ]
    }
  }
} as unknown as WarehouseExpanded;

const render = () =>
  renderToStaticMarkup(
    <QueryClientProvider client={new QueryClient()}>
      <MemoryRouter>
        <AssembleFreight warehouse={warehouse} onSuccess={() => {}} />
      </MemoryRouter>
    </QueryClientProvider>
  );

describe('AssembleFreight', () => {
  test('subscription list and discovery table scroll independently', () => {
    const html = render();

    // The split view is height-capped so neither column can grow the tab.
    expect(html).toContain('max-h-[70vh]');

    // The subscription column scrolls on its own; previously it had no
    // overflow handling and the whole tab scrolled instead.
    expect(html).toContain('overflow-y-auto');

    // The discovery table column keeps its own scroll container.
    expect(html).toContain('overflow-auto');
  });
});
