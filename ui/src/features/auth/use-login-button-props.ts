import { ButtonProps } from 'antd';

import { useTheme } from '@ui/features/common/theme/use-theme';

// useLoginButtonProps styles a login button as the page's main action, a solid
// fill, or as the alternative to it, an outline. The main action takes the
// brand navy in light; on the dark page the primary reads too dark, so there it
// is the theme's near-white solid.
export const useLoginButtonProps = (primary?: boolean): Pick<ButtonProps, 'color' | 'variant'> => {
  const { isDark } = useTheme();
  if (!primary) {
    return { color: 'default', variant: 'outlined' };
  }
  return { color: isDark ? 'default' : 'primary', variant: 'solid' };
};
