import { describe, expect, test } from 'vitest';

import { FreightRequest, Stage } from '@ui/gen/api/v2/models';

import { getStageSources, getStageWarehouses } from './stage-sources';

const request = (origin: string, sources: { direct?: boolean; stages?: string[] }) =>
  ({ origin: { kind: 'Warehouse', name: origin }, sources }) as FreightRequest;

const stage = (...requestedFreight: FreightRequest[]): Stage =>
  ({ metadata: { name: 'test' }, spec: { requestedFreight } }) as Stage;

describe('getStageSources()', () => {
  test.each([
    {
      name: 'a Stage requesting nothing has no sources',
      stage: stage(),
      expected: []
    },
    {
      name: 'straight from a Warehouse',
      stage: stage(request('guestbook', { direct: true })),
      expected: [{ label: 'warehouse', names: ['guestbook'] }]
    },
    {
      name: 'from a Stage upstream',
      stage: stage(request('guestbook', { stages: ['dev'] })),
      expected: [{ label: 'stage', names: ['dev'] }]
    },
    {
      name: 'from several Stages, each named once',
      stage: stage(
        request('guestbook', { stages: ['dev', 'qa'] }),
        request('redis', { stages: ['dev'] })
      ),
      expected: [{ label: 'stages', names: ['dev', 'qa'] }]
    },
    {
      name: 'from several Warehouses',
      stage: stage(request('guestbook', { direct: true }), request('redis', { direct: true })),
      expected: [{ label: 'warehouses', names: ['guestbook', 'redis'] }]
    },
    {
      name: 'from a Warehouse and a Stage, Warehouses first',
      stage: stage(request('guestbook', { stages: ['dev'] }), request('redis', { direct: true })),
      expected: [
        { label: 'warehouse', names: ['redis'] },
        { label: 'stage', names: ['dev'] }
      ]
    }
  ])('$name', ({ stage, expected }) => {
    expect(getStageSources(stage)).toEqual(expected);
  });
});

describe('getStageWarehouses()', () => {
  test.each([
    {
      name: 'a Stage requesting nothing has no Warehouses',
      stage: stage(),
      expected: []
    },
    {
      name: 'the origin, whether direct or through a Stage upstream',
      stage: stage(request('guestbook', { stages: ['dev'] }), request('redis', { direct: true })),
      expected: ['guestbook', 'redis']
    },
    {
      name: 'each Warehouse once',
      stage: stage(
        request('guestbook', { direct: true }),
        request('guestbook', { stages: ['dev'] })
      ),
      expected: ['guestbook']
    }
  ])('$name', ({ stage, expected }) => {
    expect(getStageWarehouses(stage)).toEqual(expected);
  });
});
