import { ref, watch } from 'vue'
import { isDark } from '../theme/mode.js'

// 深色主题和日期本地化依赖按需加载，不在浅色首屏或未用到日期控件时打入入口包。
export const darkThemeRef = ref(null)
export const dateLocaleRef = ref(null)

let darkThemePromise = null
let dateLocalePromise = null

export function ensureDarkTheme() {
  if (darkThemeRef.value) return Promise.resolve(darkThemeRef.value)
  darkThemePromise ??= import('naive-ui/es/themes/dark').then(module => {
    darkThemeRef.value = module.darkTheme ?? module.default ?? null
    return darkThemeRef.value
  })
  return darkThemePromise
}

export function ensureDateZhCN() {
  if (dateLocaleRef.value) return Promise.resolve(dateLocaleRef.value)
  dateLocalePromise ??= import('naive-ui/es/locales/date/zhCN').then(module => {
    dateLocaleRef.value = module.default ?? module.dateZhCN ?? null
    return dateLocaleRef.value
  })
  return dateLocalePromise
}

watch(
  isDark,
  active => {
    if (active && !darkThemeRef.value) void ensureDarkTheme()
  },
  { immediate: true }
)
