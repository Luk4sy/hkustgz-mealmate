import { useMemo, useRef } from 'react'
import { createDemoAdapter } from '../adapters/demo/index.ts'
import { createHttpAdapter } from '../adapters/http/index.ts'
import type { MealMateAdapter } from '../adapters/types.ts'
import type { Locale } from '../contracts/domain.ts'
import { I18nProvider, readStoredLocale, useI18n } from '../i18n/I18n.tsx'
import { AgentProvider } from '../state/AgentProvider.tsx'
import { AppShell } from '../components/layout/AppShell.tsx'
import { EmptyState } from '../components/common/Bits.tsx'
import { AgentPage } from '../pages/AgentPage.tsx'
import { DishPage } from '../pages/DishPage.tsx'
import { ExplorePage } from '../pages/ExplorePage.tsx'
import { HomePage } from '../pages/HomePage.tsx'
import { ProfilePage } from '../pages/ProfilePage.tsx'
import { RestaurantPage } from '../pages/RestaurantPage.tsx'
import { useRoute } from './useRoute.ts'

function Pages(): React.JSX.Element {
  const routeState = useRoute()
  const { route } = routeState
  const { t } = useI18n()
  let page: React.JSX.Element
  switch (route.name) {
    case 'home': page = <HomePage />; break
    case 'agent': page = <AgentPage key={route.conversationId ?? 'new'} conversationId={route.conversationId} />; break
    case 'explore': page = <ExplorePage query={route} />; break
    case 'restaurant': page = <RestaurantPage key={route.id} id={route.id} />; break
    case 'dish': page = <DishPage key={route.id} id={route.id} variantId={route.variantId ?? null} />; break
    case 'profile': page = <ProfilePage />; break
    case 'notFound':
      page = (
        <div className="page">
          <EmptyState title={t('notFound.title')}><a className="btn btn-ghost" href="#/">{t('notFound.action')}</a></EmptyState>
        </div>
      )
  }
  return <AppShell routeState={routeState}>{page}</AppShell>
}

/**
 * Chooses the backend adapter. Demo is the default; `VITE_MEALMATE_ADAPTER=http`
 * selects the native Backend V2 conversation adapter.
 */
export function createAdapter(locale: () => Locale, mode = import.meta.env?.VITE_MEALMATE_ADAPTER): MealMateAdapter {
  return mode === 'http' ? createHttpAdapter({ locale }) : createDemoAdapter({ locale })
}

export function App({ adapter }: { adapter?: MealMateAdapter }): React.JSX.Element {
  const initial = useMemo(() => readStoredLocale(), [])
  const localeRef = useRef<Locale>(initial)
  const resolved = useMemo(() => adapter ?? createAdapter(() => localeRef.current), [adapter])
  return (
    <I18nProvider initial={initial} onChange={(next) => { localeRef.current = next }}>
      <AgentProvider adapter={resolved}>
        <Pages />
      </AgentProvider>
    </I18nProvider>
  )
}
