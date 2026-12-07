/**
 * Brand elements derived from src/assets/brand/mealmate-logo.png.
 *
 * - `Mascot`: the character (with fork, spoon, bowl and stars), cut from the
 *   logo without the wordmark; transparent background, original proportions.
 * - `Sparkle`, `SproutBowl`: small redrawings of the logo's star and rice bowl
 *   in the logo's colours and outline, for decoration only.
 *
 * All of them are decorative (`aria-hidden`); the text next to them carries
 * the meaning. Use sparingly: one brand element per view.
 */
import mascotUrl from '../../assets/brand/mealmate-mascot.webp'

const OUTLINE = '#702904'

export function Mascot({ width, className = '' }: { width: number; className?: string }): React.JSX.Element {
  // mealmate-mascot.webp is 560 × 467.
  return <img className={`mascot ${className}`.trim()} src={mascotUrl} alt="" aria-hidden="true" width={width} height={Math.round(width * 467 / 560)} decoding="async" />
}

export function Sparkle({ size = 16, className = '' }: { size?: number; className?: string }): React.JSX.Element {
  return (
    <svg className={`sparkle ${className}`.trim()} viewBox="0 0 24 24" width={size} height={size} aria-hidden="true">
      <path d="M12 2.5c.9 5.2 4.1 8.4 9.5 9.5c-5.4 1.1-8.6 4.3-9.5 9.5c-.9-5.2-4.1-8.4-9.5-9.5c5.4-1.1 8.6-4.3 9.5-9.5z"
        fill="var(--gold)" stroke={OUTLINE} strokeWidth="1.5" strokeLinejoin="round" />
    </svg>
  )
}

export function SproutBowl({ size = 64, className = '' }: { size?: number; className?: string }): React.JSX.Element {
  return (
    <svg className={`sprout-bowl ${className}`.trim()} viewBox="0 0 64 56" width={size} height={size * 56 / 64} aria-hidden="true" fill="none" strokeLinecap="round" strokeLinejoin="round">
      <path d="M23 9l2 5M32 6v6M41 9l-2 5" stroke="var(--gold)" strokeWidth="2.6" />
      <path d="M15 30c3-9 10-13 17-13s14 4 17 13z" fill="#fffaf0" stroke={OUTLINE} strokeWidth="2" />
      <path d="M9 30h46c-1 12-10 20-23 20S10 42 9 30z" fill="#fcf2de" stroke={OUTLINE} strokeWidth="2.2" />
      <path d="M32 46v-6" stroke="var(--leaf)" strokeWidth="2" />
      <path d="M32 41c-1.5-4-5-5.5-8.5-4.5c1 3.6 4.6 5.3 8.5 4.5zM32 41c1.5-4 5-5.5 8.5-4.5c-1 3.6-4.6 5.3-8.5 4.5z" fill="var(--leaf)" />
    </svg>
  )
}
