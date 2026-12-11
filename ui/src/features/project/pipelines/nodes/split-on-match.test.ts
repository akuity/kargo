import { describe, expect, it } from 'vitest';

import { splitOnMatch } from './split-on-match';

describe('splitOnMatch', () => {
  it('returns the text whole for an empty query', () => {
    expect(splitOnMatch('prod-eu', '')).toEqual([{ text: 'prod-eu', match: false }]);
  });

  it('returns nothing for empty text', () => {
    expect(splitOnMatch('', '')).toEqual([]);
    expect(splitOnMatch('', 'prod')).toEqual([]);
  });

  it('returns the text whole when nothing matches', () => {
    expect(splitOnMatch('prod-eu', 'qa')).toEqual([{ text: 'prod-eu', match: false }]);
  });

  it('marks a match in the middle', () => {
    expect(splitOnMatch('prod-eu-west', 'eu')).toEqual([
      { text: 'prod-', match: false },
      { text: 'eu', match: true },
      { text: '-west', match: false }
    ]);
  });

  it('marks matches at both ends', () => {
    expect(splitOnMatch('eu-prod-eu', 'eu')).toEqual([
      { text: 'eu', match: true },
      { text: '-prod-', match: false },
      { text: 'eu', match: true }
    ]);
  });

  it('marks adjacent matches separately', () => {
    expect(splitOnMatch('aaaa', 'aa')).toEqual([
      { text: 'aa', match: true },
      { text: 'aa', match: true }
    ]);
  });

  it('matches case-insensitively and keeps the original case', () => {
    expect(splitOnMatch('Prod-EU', 'eu')).toEqual([
      { text: 'Prod-', match: false },
      { text: 'EU', match: true }
    ]);
  });

  it('marks the whole text when it is the query', () => {
    expect(splitOnMatch('prod', 'PROD')).toEqual([{ text: 'prod', match: true }]);
  });
});
