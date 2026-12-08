import { describe, expect, test } from 'vitest';

import { Freight } from '@ui/gen/api/v2/models';

import { filterFreightBySource } from './source-catalogue-utils';

const freight: Freight = {
  metadata: { name: 'f' },
  images: [{ repoURL: 'image-repo', tag: 'v1' }],
  commits: [{ repoURL: 'git-repo', id: 'abc' }]
};

describe('filterFreightBySource', () => {
  test('keeps the same freight when no source is chosen', () => {
    expect(filterFreightBySource([])(freight)).toBe(freight);
  });

  test('keeps the same freight when every source is chosen', () => {
    expect(filterFreightBySource([''])(freight)).toBe(freight);
  });

  test('keeps only the chosen sources, in a copy', () => {
    const filtered = filterFreightBySource(['image-repo'])(freight);

    expect(filtered).not.toBe(freight);
    expect(filtered?.images).toEqual(freight.images);
    expect(filtered?.commits).toEqual([]);
    expect(freight.commits).toHaveLength(1);
  });

  test('drops freight with none of the chosen sources', () => {
    expect(filterFreightBySource(['other-repo'])(freight)).toBeNull();
  });
});
