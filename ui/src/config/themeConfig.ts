import { theme, ThemeConfig } from 'antd';
import { AliasToken, MapToken } from 'antd/es/theme/interface';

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
export const token: Partial<AliasToken> = {
  ...sharedToken,
  ...statusTextToken,
  colorText: '#454545',
  colorBgLayout: '#f2f3f6',
  // The freight tiles' artifact blue, instead of AntD's #1677ff.
  colorLink: '#1d39c4',
  // AntD derives a heavy dark halo from the navy, drawn under primary buttons
  // and around focused radios; keep it faint.
  controlOutline: 'rgba(48, 71, 108, 0.1)'
};

// Dark popups blend into the page, so give them a faint edge and a shadow.
// app.less mirrors this for popovers and tooltips: keep the two in step.
const darkFloatingShadow =
  'inset 0 0 0 1px rgba(255, 255, 255, 0.1), 0 6px 16px 0 rgba(0, 0, 0, 0.25)';

// Softer card border on the dark page; app.less restores the regular one on
// drawers and modals, where this one vanishes.
const darkCardBorder = '#383838';

const darkBorder = '#444444';
const darkControlBorder = '#505050';

// Dark overrides. The navy primary is too dark for the accents AntD derives from
// it on dark surfaces, so lighten it; links are text and need to be brighter
// still. colorPrimary and colorLink are seeds the dark algorithm regenerates:
// they render as #476088 and #6b8bb9. colorBgBase lifts off pure black (page
// #141414, containers #282828).
const darkToken: Partial<AliasToken> = {
  ...sharedToken,
  colorPrimary: '#506d9c',
  colorBgBase: '#141414',
  colorLink: '#7aa0d6',
  colorLinkHover: '#97b6e2',
  colorLinkActive: '#6690cc',
  // The derived #565656 outlines controls too brightly.
  colorBorder: darkControlBorder,
  colorBorderDisabled: darkControlBorder,
  boxShadowSecondary: darkFloatingShadow,
  boxShadow: darkFloatingShadow,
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

// Fields show focus by their border alone, without AntD's ring.
const noFocusRing = { activeShadow: 'none' };

const lightComponents: ThemeConfig['components'] = {
  ...sharedComponents,
  Input: noFocusRing,
  InputNumber: noFocusRing,
  DatePicker: noFocusRing,
  Select: { activeOutlineColor: 'transparent' },
  Menu: {
    ...sharedComponents.Menu,
    itemActiveBg: '#e3e6eb',
    itemSelectedBg: '#e3e6eb',
    itemHoverBg: token.colorBgLayout
  },
  Layout: {
    ...sharedComponents.Layout,
    headerBg: '#fff'
  }
};

// Neutral-control hover/active accents: white text (blue reads too dark), with a
// softer translucent-white border (solid #fff looks harsh).
const darkAccentWhite = '#fff';
const darkAccentBorder = 'rgba(255, 255, 255, 0.3)';

// Fields hover and focus in greys like buttons, not the blue primary; focus is
// a step brighter than hover.
const darkFieldFocusBorder = 'rgba(255, 255, 255, 0.45)';
const darkField = {
  ...noFocusRing,
  hoverBorderColor: darkAccentBorder,
  activeBorderColor: darkFieldFocusBorder
};

const darkRecessBg = 'rgba(0, 0, 0, 0.2)';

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
  Input: darkField,
  InputNumber: darkField,
  DatePicker: darkField,
  // Select (and AutoComplete) takes the ring as a bare color.
  Select: {
    hoverBorderColor: darkAccentBorder,
    activeBorderColor: darkFieldFocusBorder,
    activeOutlineColor: 'transparent'
  },
  // Labels and headers shaded darker than their surface, as on light. The
  // default translucent colorSplit is too bright on drawers.
  Descriptions: {
    labelBg: darkRecessBg,
    colorSplit: darkBorder
  },
  Collapse: {
    headerBg: darkRecessBg
  },
  // Solid, as sticky headers cover the rows scrolling under them.
  Table: {
    headerBg: '#202020'
  },
  Card: {
    ...sharedComponents.Card,
    headerBg: darkRecessBg,
    colorFillAlter: darkRecessBg,
    colorBorderSecondary: darkCardBorder
  },
  // The default shimmer is brighter than the cards it stands in for.
  Skeleton: {
    gradientFromColor: 'rgba(255, 255, 255, 0.05)',
    gradientToColor: 'rgba(255, 255, 255, 0.09)'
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
  },
  // The default #565656 stands out from the other popups.
  Tooltip: {
    colorBgSpotlight: '#333333'
  }
};

export const themeConfig = (isDark: boolean): ThemeConfig => ({
  algorithm: isDark ? theme.darkAlgorithm : theme.defaultAlgorithm,
  token: isDark ? darkToken : token,
  components: isDark ? darkComponents : lightComponents
});
