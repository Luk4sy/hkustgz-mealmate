import { NotConnectedError } from '../types.ts'
import type { MealMateAdapter } from '../types.ts'

import { HttpClient, type HttpClientOptions } from '../../services/http.ts'
import type { Locale } from '../../contracts/domain.ts'
import type { StorageLike } from '../../features/storage.ts'
import { browserSessionStorage, createPendingSubmissions } from './v2Pending.ts'
import { createV2Agent } from './v2Agent.ts'

export function createHttpAdapter(options: HttpClientOptions & { locale?: () => Locale; storage?: StorageLike | null } = {}): MealMateAdapter {
  const storage = options.storage === undefined ? browserSessionStorage() : options.storage
  const fail = (feature: string) => () => Promise.reject(new NotConnectedError(feature))
  return {
    mode: 'http',
    agent: {
      ...createV2Agent(new HttpClient(options), options.locale ?? (() => 'zh'), createPendingSubmissions(storage)),
      deleteConversation: fail('agent.deleteConversation'),
    },
    catalog: {
      listCategories: fail('catalog.listCategories'),
      listAreas: fail('catalog.listAreas'),
      searchRestaurants: fail('catalog.searchRestaurants'),
      searchDishes: fail('catalog.searchDishes'),
      getRestaurant: fail('catalog.getRestaurant'),
      getDish: fail('catalog.getDish'),
    },
    profile: {
      getAccount: fail('profile.getAccount'),
      getSettings: fail('profile.getSettings'),
      saveSettings: fail('profile.saveSettings'),
    },
  }
}
