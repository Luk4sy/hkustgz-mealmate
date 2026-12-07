import type { Locale } from '../../contracts/domain.ts'
import type { MealMateAdapter, ProfileAdapter, ProfileSettings } from '../types.ts'
import { createDemoAgent } from './agent.ts'
import type { DemoStore } from './agent.ts'
import { createDemoCatalog } from './catalog.ts'
import { DEMO_ACCOUNT } from './data.ts'
import { wait } from './wait.ts'

const SETTINGS_KEY = 'mealmate.v2.demo.settings'

function createDemoProfile(initialLocale: Locale): ProfileAdapter {
  let settings: ProfileSettings = { preferences: '', restrictions: '', locale: initialLocale }
  try {
    const raw = globalThis.localStorage?.getItem(SETTINGS_KEY)
    if (raw) settings = { ...settings, ...(JSON.parse(raw) as Partial<ProfileSettings>) }
  } catch { /* demo only */ }
  return {
    async getAccount(signal) {
      await wait(60, signal)
      return DEMO_ACCOUNT
    },
    async getSettings(signal) {
      await wait(60, signal)
      return settings
    },
    async saveSettings(next, signal) {
      await wait(240, signal)
      settings = { ...next }
      try { globalThis.localStorage?.setItem(SETTINGS_KEY, JSON.stringify(settings)) } catch { /* demo only */ }
      return settings
    },
  }
}

export function createDemoAdapter(options: { locale: () => Locale; store?: DemoStore; speed?: number }): MealMateAdapter {
  return {
    mode: 'demo',
    agent: createDemoAgent({ locale: options.locale, store: options.store, speed: options.speed }),
    catalog: createDemoCatalog(options.speed === 0 ? 0 : 180),
    profile: createDemoProfile(options.locale()),
  }
}
