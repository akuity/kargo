import { describe, expect, test } from 'vitest';

import { canPromoteInstantly, dropToPromoteTitle, isInstantPromoteHeld } from './instant-promote';

const eventWith = (fields: object) => fields as Event;

describe('instant promote helpers', () => {
  test('isInstantPromoteHeld is false without an event', () => {
    expect(isInstantPromoteHeld(null)).toBe(false);
  });

  test('isInstantPromoteHeld is false for an event without modifiers', () => {
    expect(isInstantPromoteHeld(eventWith({ type: 'focus' }))).toBe(false);
  });

  test('isInstantPromoteHeld follows the shift flag', () => {
    expect(isInstantPromoteHeld(eventWith({ shiftKey: false }))).toBe(false);
    expect(isInstantPromoteHeld(eventWith({ shiftKey: true }))).toBe(true);
  });

  test('dropToPromoteTitle names the kind of promotion', () => {
    expect(dropToPromoteTitle(false, false)).toBe('Drop to promote');
    expect(dropToPromoteTitle(true, false)).toBe('Drop to promote downstream');
  });

  test('dropToPromoteTitle says when the drop promotes instantly', () => {
    expect(dropToPromoteTitle(false, true)).toBe('Drop to promote instantly');
    expect(dropToPromoteTitle(true, true)).toBe('Drop to promote downstream instantly');
  });
});

describe('canPromoteInstantly', () => {
  test('a drag started with the pointer can promote instantly', () => {
    expect(canPromoteInstantly(eventWith({ type: 'pointerdown' }))).toBe(true);
  });

  test('a drag started from the keyboard cannot', () => {
    expect(canPromoteInstantly(eventWith({ type: 'keydown' }))).toBe(false);
  });
});
