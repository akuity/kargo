import { describe, expect, test } from 'vitest';

import { pageBack } from './use-freight-carousel';

describe('pageBack', () => {
  test('pages back by a stride', () => {
    expect(pageBack(3000, 1000)).toBe(2000);
  });

  test('keeps an offset a pixel or more past the start', () => {
    expect(pageBack(1001, 1000)).toBe(1);
  });

  test('stops at the start', () => {
    expect(pageBack(500, 1000)).toBe(0);
  });

  test('lands on the start after paging right and back by fractional strides', () => {
    // a stride for which adding it up seven times and taking it away again
    // leaves a fraction of a pixel
    const stride = 2985.5457679928313;
    let offset = 0;
    for (let i = 0; i < 7; i++) {
      offset += stride;
    }
    for (let i = 0; i < 7; i++) {
      offset = pageBack(offset, stride);
    }

    expect(offset).toBe(0);
  });
});
