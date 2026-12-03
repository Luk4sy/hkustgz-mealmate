import { NotConnectedError } from '../types.ts'
import type { MealMateAdapter } from '../types.ts'

import { HttpClient, type HttpClientOptions } from '../../services/http.ts'
import type { Locale } from '../../contracts/domain.ts'
import type { StorageLike } from '../../features/storage.ts'
import { browserSessionStorage, createPendingSubmissions } from './v2Pending.ts'
import { createV2Agent } from './v2Agent.ts'
import { createV2Catalog } from './catalog.ts'

export function createHttpAdapter(options: HttpClientOptions & { locale?: () => Locale; storage?: StorageLike | null } = {}): MealMateAdapter {
  const storage = options.storage === undefined ? browserSessionStorage() : options.storage
  const fail = (feature: string) => () => Promise.reject(new NotConnectedError(feature))
  const client = new HttpClient(options)
  return {
    mode: 'http',
    agent: {
      ...createV2Agent(client, options.locale ?? (() => 'zh'), createPendingSubmissions(storage)),
      deleteConversation: fail('agent.deleteConversation'),
    },
    catalog: {
      // No facet endpoint in Backend V2, so listCategories is omitted.
      ...createV2Catalog(client),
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
