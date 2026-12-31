import { useThemeContext } from '@/contexts/ThemeContext';

// 主题 Hook 的便捷封装，保持向后兼容
export const useTheme = () => {
  const { theme, setTheme, isDark } = useThemeContext();
  return { theme, setTheme, isDark };
};
