import { useState } from 'react'
import { Icon } from '../common/Icon.tsx'

// Bundled logos are named after the stable Catalog restaurant ID.
const logos = import.meta.glob<string>('/src/assets/restaurant-logos/*.{png,jpg}', {
  eager: true, import: 'default', query: '?url',
})

export function RestaurantLogo({ restaurantId, size = 'md' }: {
  restaurantId: string
  size?: 'sm' | 'md' | 'lg'
}): React.JSX.Element {
  const [failed, setFailed] = useState<string | null>(null)
  const stem = `/src/assets/restaurant-logos/${restaurantId}`
  const url = logos[`${stem}.png`] ?? logos[`${stem}.jpg`]
  const showImage = Boolean(url && failed !== url)

  return (
    <span className={`restaurant-logo restaurant-logo-${size}${showImage ? ' has-image' : ''}`} aria-hidden="true">
      {showImage
        ? <img src={url} alt="" decoding="async" onError={() => setFailed(url)} />
        : <Icon name="store" size={size === 'lg' ? 26 : size === 'sm' ? 16 : 20} />}
    </span>
  )
}
