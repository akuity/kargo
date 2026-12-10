import { theme, ThemeConfig } from 'antd';
import { MapToken } from 'antd/es/theme/interface';

// Tokens shared by light and dark; mode-specific values live in the blocks below.
const sharedToken: Partial<MapToken> = {
  colorPrimary: '#30476c',
  fontSizeHeading1: 28,
  fontSizeHeading2: 24,
  fontSizeHeading3: 20,
  fontSizeHeading4: 18,
  fontSizeHeading5: 14,
  borderRadius: 8,
  fontFamily: 'Poppins, sans-serif'
};

// The status text colors AntD derives are tuned as fills, not as type: stock
// `colorWarningText` is #faad14, which is 1.9:1 on white, where the pipeline
// and the tables set status at 10-12px. These sit on the WCAG AA bar instead
// -- 12px semibold is not large text, so the bar is 4.5:1, not 3:1 -- and they
// back `<Typography.Text type=...>` as well as `--kargo-color-*-text`.
//
// Success and warning are the most saturated colors to be had at that bar in
// their hue, which is as light as the standard allows: every color at 4.5:1
// carries the same luminance, so chroma is all there is left to spend. Neither
// is an AntD palette step, since the palette steps from under the bar to well
// past it. Warning is orange rather than gold because yellow carries most of a
// color's luminance, and the gold that clears the bar is a brown.
const statusTextToken: Partial<MapToken> = {
  colorSuccessText: '#008a00',
  colorErrorText: '#cf1322',
  colorWarningText: '#c85100',
  colorInfoText: '#0958d9'
};

// Light overrides. Also exported for vite.config.mts to seed build-time LESS vars.
export const token: Partial<MapToken> = {
  ...sharedToken,
  ...statusTextToken,
  colorText: '#454545',
  colorBgLayout: '#f7f8fa'
};

// Dark overrides. The navy primary is too dark for the accents AntD derives from
// it on dark surfaces, so lighten it; links are text and need to be brighter
// still. colorBgBase lifts off pure black (page #141414, containers #282828).
const darkToken: Partial<MapToken> = {
  ...sharedToken,
  colorPrimary: '#506d9c',
  colorBgBase: '#141414',
  colorLink: '#7aa0d6',
  colorLinkHover: '#97b6e2',
  colorLinkActive: '#6690cc',
  // The same statuses a step the other way, since the container they sit on is
  // #282828. The dark algorithm's own values are darker than its light ones and
  // leave `colorInfoText` at 2.8:1 there.
  colorSuccessText: '#73d13d',
  colorErrorText: '#ff7875',
  colorWarningText: '#ffc53d',
  colorInfoText: '#69b1ff'
};

const sharedComponents: ThemeConfig['components'] = {
  Card: { borderRadius: 8 },
  Button: { contentFontSizeSM: 13 },
  Layout: { headerHeight: 50, headerPadding: '0 16px' },
  Menu: { itemHeight: 36, subMenuItemBg: 'transparent', subMenuItemSelectedColor: 'inherit' }
};

const lightComponents: ThemeConfig['components'] = {
  ...sharedComponents,
  Menu: {
    ...sharedComponents.Menu,
    itemActiveBg: '#ebedf1',
    itemSelectedBg: '#ebedf1',
    itemHoverBg: '#f8f9fb'
  },
  Layout: {
    ...sharedComponents.Layout,
    headerBg: '#fff'
  }
};

// Neutral-control hover/active accents: white text (blue reads too dark), with a
// softer translucent-white border (solid #fff looks harsh).
const darkAccentWhite = '#fff';
const darkAccentBorder = 'rgba(255, 255, 255, 0.45)';

// The chrome tone on dark -- the top bar, and the sidebar's --kargo-sidebar-bg
// in app.less -- a step up from the page.
export const darkChromeBg = '#1f1f1f';

const darkComponents: ThemeConfig['components'] = {
  ...sharedComponents,
  Button: {
    ...sharedComponents.Button,
    defaultHoverColor: darkAccentWhite,
    defaultHoverBorderColor: darkAccentBorder,
    defaultActiveColor: darkAccentWhite,
    defaultActiveBorderColor: darkAccentBorder
  },
  Tabs: {
    itemSelectedColor: darkAccentWhite,
    itemHoverColor: darkAccentWhite,
    itemActiveColor: darkAccentWhite,
    inkBarColor: darkAccentWhite
  },
  Pagination: {
    itemActiveColor: darkAccentWhite, // active page defaults to the too-dark blue
    itemActiveColorHover: darkAccentWhite
  },
  Menu: {
    ...sharedComponents.Menu,
    itemActiveBg: 'rgba(255, 255, 255, 0.08)',
    itemSelectedBg: 'rgba(255, 255, 255, 0.08)',
    itemHoverBg: 'rgba(255, 255, 255, 0.04)',
    itemSelectedColor: darkAccentWhite // else colorPrimary reads too dark
  },
  // Dropdown menus are styled apart from Menu, and colour their selected item
  // with colorPrimary -- the only place they use it. The primary itself reads
  // too dim there, so borrow a brighter blue from the links.
  Dropdown: {
    colorPrimary: darkToken.colorLinkActive
  },
  Layout: {
    ...sharedComponents.Layout,
    headerBg: darkChromeBg
  },
  Segmented: {
    trackBg: darkChromeBg
  }
};

export const themeConfig = (isDark: boolean): ThemeConfig => ({
  algorithm: isDark ? theme.darkAlgorithm : theme.defaultAlgorithm,
  token: isDark ? darkToken : token,
  components: isDark ? darkComponents : lightComponents
});
