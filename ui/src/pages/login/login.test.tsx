import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { MemoryRouter } from 'react-router-dom';
import { afterAll, beforeAll, describe, expect, test, vi } from 'vitest';

import { paths } from '@ui/config/paths';
import { AuthContext } from '@ui/features/auth/context/auth-context';
import { ThemeContext } from '@ui/features/common/theme/theme-context';
import type { PublicConfig } from '@ui/gen/api/v2/models';
import { getGetPublicConfigQueryKey } from '@ui/gen/api/v2/system/system';

import { Login } from './login';

const oidcConfig = { issuerUrl: 'https://kargo.example.com/dex', clientId: 'kargo' };

// The page's markup, rendered as a signed-out visitor sees it.
const render = (publicConfig: PublicConfig, isDark = false) => {
  const queryClient = new QueryClient();
  queryClient.setQueryData(getGetPublicConfigQueryKey(), { data: publicConfig, status: 200 });
  return renderWith(queryClient, isDark);
};

// The page's markup over the public config the client holds.
const renderWith = (queryClient: QueryClient, isDark = false) =>
  renderToStaticMarkup(
    <QueryClientProvider client={queryClient}>
      <ThemeContext.Provider value={{ mode: isDark ? 'dark' : 'light', isDark, setMode: () => {} }}>
        <AuthContext.Provider value={{ isLoggedIn: false, login: () => {}, logout: () => {} }}>
          <MemoryRouter initialEntries={[paths.login]}>
            <Login />
          </MemoryRouter>
        </AuthContext.Provider>
      </ThemeContext.Provider>
    </QueryClientProvider>
  );

// The markup as text, the way it reads: tags gone.
const text = (markup: string) => markup.replace(/<[^>]*>/g, '');

// The classes of the button that reads `label`.
const buttonClasses = (markup: string, label: string) => {
  const button = [...markup.matchAll(/<button[^>]*class="([^"]*)"[^>]*>(.*?)<\/button>/g)].find(
    (match) => text(match[2]) === label
  );
  expect(button, `no button reads ${label}`).toBeDefined();
  return button?.[1].split(' ') ?? [];
};

describe('Login', () => {
  // Tests run without a DOM; single sign-on reads the callback URL off the
  // window.
  beforeAll(() => {
    vi.stubGlobal('window', {
      location: {
        origin: 'https://kargo.example.com',
        pathname: paths.login,
        search: ''
      }
    });
  });
  afterAll(() => {
    vi.unstubAllGlobals();
  });

  test('offers the admin login first, then single sign-on', () => {
    const markup = render({ adminAccountEnabled: true, oidcConfig });
    const page = text(markup);
    expect(page).toContain('Use the admin password or your SSO account.');
    expect(page).toMatch(/Admin password.*Sign in.*or.*Sign in with SSO/);
    expect(buttonClasses(markup, 'Sign in')).toContain('ant-btn-variant-solid');
    expect(buttonClasses(markup, 'Sign in with SSO')).toContain('ant-btn-variant-outlined');
  });

  test('gives the main action the primary color in the light theme', () => {
    const markup = render({ adminAccountEnabled: true, oidcConfig });
    expect(buttonClasses(markup, 'Sign in')).toContain('ant-btn-color-primary');
  });

  test('gives the main action the neutral solid in the dark theme', () => {
    const markup = render({ adminAccountEnabled: true, oidcConfig }, true);
    const classes = buttonClasses(markup, 'Sign in');
    expect(classes).toContain('ant-btn-color-default');
    expect(classes).toContain('ant-btn-variant-solid');
  });

  test('offers only the admin login without single sign-on', () => {
    const markup = render({ adminAccountEnabled: true });
    const page = text(markup);
    expect(page).toContain('Use the admin password.');
    expect(page).not.toContain('Sign in with SSO');
    expect(markup).not.toContain('ant-divider');
  });

  test('makes single sign-on the main action without the admin account', () => {
    const markup = render({ adminAccountEnabled: false, oidcConfig });
    const page = text(markup);
    expect(page).toContain('Use your SSO account.');
    expect(page).not.toContain('Admin password');
    expect(buttonClasses(markup, 'Sign in with SSO')).toContain('ant-btn-variant-solid');
  });

  test('says when no login is enabled', () => {
    const page = text(render({ adminAccountEnabled: false }));
    expect(page).toContain('Login is disabled');
    expect(page).not.toContain('Use the admin password');
    expect(page).not.toContain('Admin password');
    expect(page).not.toContain('Sign in with SSO');
  });

  test('says when the sign-in options fail to load', async () => {
    // Without a DOM the fetch can't fail while the page is up, so it fails
    // first. retryOnMount: false stops the page taking its render for a
    // fresh attempt and showing the spinner instead.
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, retryOnMount: false } }
    });
    await queryClient.prefetchQuery({
      queryKey: getGetPublicConfigQueryKey(),
      queryFn: () => Promise.reject(new Error('unreachable'))
    });
    const page = text(renderWith(queryClient));
    expect(page).toContain('Reload the page to try again.');
    expect(page).not.toContain('Admin password');
    expect(page).not.toContain('Login is disabled');
  });

  test('keeps the footer links out of the typography reset', () => {
    const markup = render({ adminAccountEnabled: true });
    const footer = markup.slice(markup.lastIndexOf('</main>'));
    expect(footer).toContain('href="https://docs.kargo.io"');
    expect(footer).toContain('href="https://github.com/akuity/kargo"');
    // Typography's link reset drops the underline on hover and focus, and draws
    // the focus ring in a color that vanishes in dark.
    expect(footer).not.toContain('ant-typography');
  });
});
