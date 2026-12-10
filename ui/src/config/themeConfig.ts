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
  colorBgLayout: '#f7f8fa',
  // Links in the deep blue a freight tile sets its artifacts in
  // (freight-artifact.tsx), rather than AntD's bright #1677ff. AntD derives
  // the hover and active steps from it.
  colorLink: '#1d39c4',
  // The focus ring around fields. AntD tints it from colorPrimaryBg, the
  // palette's palest step, but the navy is dark enough that its palest step is
  // a mid grey, and the ring comes out a dark 37% halo. The navy at the 10%
  // the ring takes from AntD's own blue.
  controlOutline: 'rgba(48, 71, 108, 0.1)'
};

// The shadow of what floats over a dark page. The dark algorithm tints its
// shadows white at all but no alpha, and nothing dark shows on a dark page
// either, so a floating surface blends into what it sits over. A faint inset
// edge sets it apart on any surface, with a black shadow under it for depth.
// app.less gives the same to the popups that cast a drop-shadow instead.
const darkFloatingShadow =
  'inset 0 0 0 1px rgba(255, 255, 255, 0.1), 0 6px 16px 0 rgba(0, 0, 0, 0.25)';

// The border of a card on the dark page. The secondary border AntD derives from
// the lifted colorBgBase is #444444, level with the controls' border, which
// rules a card off too hard there. Only cards take the softer one, and only on
// the page: on a drawer or modal (#333333) it all but vanishes, so app.less
// gives cards there the #444444 back.
const darkCardBorder = '#383838';

// Dark overrides. The navy primary is too dark for the accents AntD derives from
// it on dark surfaces, so lighten it; links are text and need to be brighter
// still. colorBgBase lifts off pure black (page #141414, containers #282828).
const darkToken: Partial<AliasToken> = {
  ...sharedToken,
  colorPrimary: '#506d9c',
  colorBgBase: '#141414',
  colorLink: '#7aa0d6',
  colorLinkHover: '#97b6e2',
  colorLinkActive: '#6690cc',
  // Lifting colorBgBase lifts the borders derived from it too: colorBorder
  // comes out #565656, which outlines buttons and inputs far brighter than the
  // app's own borders. Bring it down to #444444. Disabled controls take it
  // too, or they would be outlined brighter than enabled ones.
  colorBorder: '#444444',
  colorBorderDisabled: '#444444',
  // Popups -- Dropdown and Select menus, date pickers, submenus -- cast the
  // secondary shadow; notifications, messages and modals the primary one.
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
// softer translucent-white border (solid #fff looks harsh), a step up from the
// #444444 resting one.
const darkAccentWhite = '#fff';
const darkAccentBorder = 'rgba(255, 255, 255, 0.35)';

// Fields outline on hover in colorPrimaryHover, a light blue (#687c99) that
// jumps off the resting border as far as the buttons' used to. They take the
// buttons' hover border instead, and keep the blue for focus.
const darkFieldHover = { hoverBorderColor: darkAccentBorder };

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
  Input: darkFieldHover,
  InputNumber: darkFieldHover,
  Select: darkFieldHover,
  DatePicker: darkFieldHover,
  // Description labels and collapse headers sit on colorFillAlter, which shades
  // them darker than their surface on light but lifts them lighter on dark.
  // Shade them on dark too, so the keys recede as they do on light. On a
  // drawer or modal (#333333) that lands near a container (#282828).
  //
  // Bordered descriptions rule themselves with colorSplit, a translucent white
  // that comes out brighter than a card's border on a drawer and shifts over
  // the shaded labels; rule them with the solid #444444 the cards there take.
  Descriptions: {
    labelBg: darkRecessBg,
    colorSplit: '#444444'
  },
  Collapse: {
    headerBg: darkRecessBg
  },
  // Table headers likewise, shaded down off the container (#282828) rather
  // than lifted. Solid, as a sticky header covers the rows scrolling under it:
  // the recess over the container.
  Table: {
    headerBg: '#202020'
  },
  // Card titles too. A plain card's head is transparent and an inner card's
  // takes colorFillAlter, the one place Card uses it.
  Card: {
    ...sharedComponents.Card,
    headerBg: darkRecessBg,
    colorFillAlter: darkRecessBg,
    colorBorderSecondary: darkCardBorder
  },
  // Skeleton bars shimmer from colorFillContent to colorFill, white at 12% and
  // 18%: on the page (#141414) that is #333333-#3f3f3f, brighter than the
  // cards the content will arrive in. Keep them down near the page.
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
  // Tooltips sit on colorBgSpotlight, #565656 on dark, a light grey slab next
  // to the other popups. Put them on the elevated surface those use instead;
  // app.less gives them the same edge.
  Tooltip: {
    colorBgSpotlight: '#333333'
  }
};

export const themeConfig = (isDark: boolean): ThemeConfig => ({
  algorithm: isDark ? theme.darkAlgorithm : theme.defaultAlgorithm,
  token: isDark ? darkToken : token,
  components: isDark ? darkComponents : lightComponents
});
