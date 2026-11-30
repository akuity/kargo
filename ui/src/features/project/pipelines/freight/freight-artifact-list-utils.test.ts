import { describe, expect, test } from 'vitest';

import { getShownArtifactCount } from './freight-artifact-list-utils';

describe('getShownArtifactCount', () => {
  test('shows every artifact up to max', () => {
    expect(getShownArtifactCount(0, 3)).toBe(0);
    expect(getShownArtifactCount(2, 3)).toBe(2);
    expect(getShownArtifactCount(3, 3)).toBe(3);
  });

  test('shows a single artifact past max rather than "+1 more"', () => {
    expect(getShownArtifactCount(4, 3)).toBe(4);
  });

  test('collapses two or more past max into "+N more"', () => {
    expect(getShownArtifactCount(5, 3)).toBe(3);
    expect(getShownArtifactCount(20, 3)).toBe(3);
  });
});
