import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest';

const init = vi.fn();
const register = vi.fn();
const capture = vi.fn();

vi.mock('posthog-js', () => ({ default: { init, register, capture } }));

const config = { publicApiKey: 'phc_test', host: 'https://posthog.example.com' };

const stubWindow = (base = '') =>
  vi.stubGlobal('window', {
    __KARGO_BASE_PATH__: base,
    location: { origin: 'https://kargo.example.com' }
  });

beforeEach(() => {
  init.mockClear();
  register.mockClear();
  capture.mockClear();
  // The module remembers having started, so each test needs a fresh copy.
  vi.resetModules();
  stubWindow();
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('postHogOptions', () => {
  test('sets the host and the documented defaults, and nothing else', async () => {
    const { postHogOptions } = await import('./posthog');
    expect(postHogOptions('https://posthog.example.com')).toEqual({
      api_host: 'https://posthog.example.com',
      defaults: '2026-08-30'
    });
  });
});

describe('startPostHog', () => {
  test('starts PostHog with the given key and host', async () => {
    const { postHogOptions, startPostHog } = await import('./posthog');
    await startPostHog(config);
    expect(init).toHaveBeenCalledTimes(1);
    expect(init).toHaveBeenCalledWith('phc_test', postHogOptions('https://posthog.example.com'));
  });

  test('starts PostHog only once', async () => {
    const { startPostHog } = await import('./posthog');
    await startPostHog(config);
    await startPostHog({ ...config, publicApiKey: 'phc_other' });
    expect(init).toHaveBeenCalledTimes(1);
    expect(init).toHaveBeenCalledWith('phc_test', expect.anything());
  });

  test('attaches the instance URL to every event', async () => {
    const { startPostHog } = await import('./posthog');
    await startPostHog(config);
    expect(register).toHaveBeenCalledTimes(1);
    expect(register).toHaveBeenCalledWith({
      kargo_instance_url: 'https://kargo.example.com/'
    });
    expect(init.mock.invocationCallOrder[0]).toBeLessThan(register.mock.invocationCallOrder[0]);
  });
});

describe('instanceURL', () => {
  test('is the origin when the UI is served at the root', async () => {
    const { instanceURL } = await import('./posthog');
    expect(instanceURL()).toBe('https://kargo.example.com/');
  });

  test('includes the base path', async () => {
    stubWindow('/kargo');
    const { instanceURL } = await import('./posthog');
    expect(instanceURL()).toBe('https://kargo.example.com/kargo/');
  });
});

describe('track', () => {
  test('does nothing before PostHog has started', async () => {
    const { track } = await import('./posthog');
    expect(() => track('promotion_started')).not.toThrow();
    expect(capture).not.toHaveBeenCalled();
  });

  test('reports an event once PostHog has started', async () => {
    const { startPostHog, track } = await import('./posthog');
    await startPostHog(config);
    track('promotion_started');
    expect(capture).toHaveBeenCalledWith('promotion_started', undefined);
  });

  test('reports an event with its properties', async () => {
    const { startPostHog, track } = await import('./posthog');
    await startPostHog(config);
    track('freight_approved', { source: 'timeline' });
    expect(capture).toHaveBeenCalledWith('freight_approved', { source: 'timeline' });
  });
});
