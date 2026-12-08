import type { PostHog, PostHogConfig, Properties } from 'posthog-js';

import { basePath } from '@ui/config/base-path';

export type AnalyticsConfig = {
  publicApiKey: string;
  host: string;
};

/**
 * postHogOptions returns the options PostHog is started with: the ones its
 * documentation gives for a new installation, and nothing else. What PostHog
 * captures is therefore whatever it captures by default, as adjusted in the
 * PostHog project's own settings.
 */
export const postHogOptions = (host: string): Partial<PostHogConfig> => ({
  api_host: host,
  // The dated set of defaults PostHog's documentation gives. Among other
  // things, it counts a change of route in a single-page app as a page view.
  defaults: '2026-08-30'
});

/**
 * instanceURL returns the URL this Kargo instance's UI is served at. It is
 * attached to every event so that events from different instances reporting
 * to one PostHog project can be told apart.
 */
export const instanceURL = (): string => `${window.location.origin}${basePath()}/`;

let started = false;
let client: PostHog | undefined;

/**
 * startPostHog loads PostHog and starts reporting to it. PostHog is loaded on
 * demand so that a UI without analytics enabled never downloads it. Calls
 * after the first do nothing.
 */
export const startPostHog = async ({ publicApiKey, host }: AnalyticsConfig): Promise<void> => {
  if (started) {
    return;
  }
  started = true;
  const { default: posthog } = await import('posthog-js');
  posthog.init(publicApiKey, postHogOptions(host));
  posthog.register({ kargo_instance_url: instanceURL() });
  client = posthog;
};

/**
 * track reports that something happened, for example that a button was
 * pressed:
 *
 *   <Button onClick={() => { track('promotion_started'); promote(); }} />
 *
 * It does nothing unless an operator has enabled analytics, so callers need
 * not check. Name events for what the user did, in snake_case. Properties are
 * sent as given.
 */
export const track = (event: string, properties?: Properties): void => {
  client?.capture(event, properties);
};
