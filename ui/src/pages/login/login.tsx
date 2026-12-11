import { Card, ConfigProvider, Divider, theme, Typography } from 'antd';
import { Navigate, generatePath, useSearchParams } from 'react-router-dom';

import { isSafeRedirectPath, redirectToQueryParam } from '@ui/config/auth';
import { paths } from '@ui/config/paths';
import { AdminLogin } from '@ui/features/auth/admin-login';
import { useAuthContext } from '@ui/features/auth/context/use-auth-context';
import { OIDCLogin } from '@ui/features/auth/oidc-login';
import { LoadingState } from '@ui/features/common';
import { useDocumentTitle } from '@ui/features/common/document-title/use-document-title';
import { KargoLogo } from '@ui/features/common/logo/logo';
import { KargoLogoVariants } from '@ui/features/common/logo/types';
import { useTheme } from '@ui/features/common/theme/use-theme';
import { useGetPublicConfig } from '@ui/gen/api/v2/system/system';

// The footer is plain markup rather than Typography.Text, whose link reset would
// drop the underline on hover and focus and draw the focus ring in a color that
// vanishes in dark. The ring is the link color, as on the project tiles.
const footerLinkClassName = [
  'rounded-sm text-inherit underline underline-offset-2',
  'hover:text-[color:var(--kargo-color-text)]',
  'focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2',
  'focus-visible:outline-[color:var(--kargo-color-link)]'
].join(' ');

// Sets the footer's items apart.
const footerSeparator = (
  <span aria-hidden className='text-[color:var(--kargo-color-text-quaternary)]'>
    ·
  </span>
);

// The ways in that the card offers, in the words of its subtitle.
const subtitle = (adminAccountEnabled?: boolean, ssoEnabled?: boolean) => {
  if (adminAccountEnabled && ssoEnabled) {
    return 'Use the admin password or your SSO account.';
  }
  if (adminAccountEnabled) {
    return 'Use the admin password.';
  }
  if (ssoEnabled) {
    return 'Use your SSO account.';
  }
};

export const Login = () => {
  useDocumentTitle(['Login']);
  const { data: response, isLoading, isError } = useGetPublicConfig();
  const data = response?.data;
  const [params] = useSearchParams();
  const { isLoggedIn } = useAuthContext();
  const redirectTo = params.get(redirectToQueryParam);
  const safeRedirectTo = isSafeRedirectPath(redirectTo) ? redirectTo : null;

  const { token } = theme.useToken();
  const { isDark } = useTheme();

  const isOIDCCallback = params.has('code') && params.has('state');

  if (isLoggedIn && !isOIDCCallback) {
    return <Navigate to={safeRedirectTo ? generatePath(safeRedirectTo) : paths.home} replace />;
  }

  const description = subtitle(data?.adminAccountEnabled, !!data?.oidcConfig);

  return (
    // The pipeline graph's dotted canvas, in either theme, with the logo, the
    // card and the footer centered on it.
    <div className='kargo-pipeline-canvas box-border flex min-h-screen flex-col items-center justify-center px-4 py-10'>
      <div className='flex items-center gap-2.5'>
        {/* `!` outranks KargoLogo's default 64px width. */}
        <KargoLogo variant={KargoLogoVariants.HEAD_ONLY} className='[&_img]:!w-12' />
        <span className='text-[22px] font-semibold leading-none text-[color:var(--kargo-color-text-heading)]'>
          kargo
        </span>
      </div>

      <main className='mt-6 w-full max-w-[360px]'>
        {/* The card the pipeline's Stage nodes are drawn on, in the same
            colors. The title's line box leaves room above its letters, so the
            top padding is the narrower one. */}
        <Card styles={{ body: { padding: '24px 28px 32px' } }}>
          <Typography.Title level={4} className='!mb-1'>
            Sign in
          </Typography.Title>
          {description && (
            <Typography.Text type='secondary' className='!text-[13px]'>
              {description}
            </Typography.Text>
          )}

          <ConfigProvider
            theme={{
              components: {
                // The large controls' height, at the body text's size.
                Button: { contentFontSizeLG: token.fontSize, fontWeight: 600 },
                // On dark, set the field into the card in the page's color.
                ...(isDark && {
                  Input: {
                    colorBgContainer: token.colorBgLayout,
                    hoverBg: token.colorBgLayout,
                    activeBg: token.colorBgLayout
                  }
                })
              }
            }}
          >
            <div className='mt-6'>
              {isLoading && <LoadingState />}
              {data?.adminAccountEnabled && <AdminLogin primary />}
              {data?.oidcConfig && data?.adminAccountEnabled && (
                <Divider plain className='!my-[18px]'>
                  <span className='text-xs text-[color:var(--kargo-color-text-tertiary)]'>or</span>
                </Divider>
              )}
              {/* Without the admin account, single sign-on is the card's one action. */}
              {data?.oidcConfig && (
                <OIDCLogin oidcConfig={data.oidcConfig} primary={!data.adminAccountEnabled} />
              )}
              {data && !data.oidcConfig && !data.adminAccountEnabled && (
                <Typography.Text>
                  Login is disabled. Please contact your system administrator.
                </Typography.Text>
              )}
              {/* The query isn't retried, so without this the card would stand
                  empty once the error's toast closes. */}
              {!data && isError && (
                <Typography.Text>
                  Couldn&apos;t load the sign-in options. Reload the page to try again.
                </Typography.Text>
              )}
            </div>
          </ConfigProvider>
        </Card>
      </main>

      {/* Wraps, centered, where an unstable build's long version would
          otherwise overflow a narrow screen. */}
      <div className='mt-4 flex flex-wrap justify-center gap-x-4 gap-y-1 text-xs text-[color:var(--kargo-color-text-secondary)]'>
        <span>Kargo {__UI_VERSION__ === 'development' ? 'dev' : __UI_VERSION__}</span>
        {footerSeparator}
        <a
          href='https://docs.kargo.io'
          target='_blank'
          rel='noreferrer'
          className={footerLinkClassName}
        >
          Docs
        </a>
        {footerSeparator}
        <a
          href='https://github.com/akuity/kargo'
          target='_blank'
          rel='noreferrer'
          className={footerLinkClassName}
        >
          GitHub
        </a>
      </div>
    </div>
  );
};
