import { useState } from "react";

const STAR_PATH = "M12 3.2l2.72 5.52 6.08.88-4.4 4.3 1.04 6.06L12 17.1l-5.44 2.86 1.04-6.06-4.4-4.3 6.08-.88L12 3.2z";

function StarIcon({ size }: { size: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" aria-hidden="true">
      <path d={STAR_PATH} />
    </svg>
  );
}

export function StarRating({
  value,
  onChange,
  readOnly = false,
  size = 16,
  label = "Rating",
}: {
  /** MediaMonkey-style value: 0–100 in half-star steps (10 = half star). */
  value: number;
  onChange?: (value: number) => void;
  readOnly?: boolean;
  size?: number;
  label?: string;
}) {
  const [hover, setHover] = useState<number | null>(null);
  const clamped = Math.min(100, Math.max(0, Math.round((Number(value) || 0) / 10) * 10));
  const display = hover ?? clamped;
  const interactive = !readOnly && Boolean(onChange);
  const stars = clamped / 20;

  return (
    <span
      className={`star-rating ${interactive ? "" : "readonly"}`}
      role={interactive ? "group" : "img"}
      aria-label={`${label}: ${stars === 0 ? "unrated" : `${stars} out of 5 stars`}`}
      onMouseLeave={() => setHover(null)}
      style={{ height: size }}
    >
      <span className="star-rating-visual" style={{ width: size * 5, height: size }} aria-hidden="true">
        {Array.from({ length: 5 }, (_, index) => {
          const fill = Math.max(0, Math.min(100, (display - index * 20) * 5));
          return (
            <span className="star-slot" key={index} style={{ width: size, height: size }}>
              <span className="star-base"><StarIcon size={size} /></span>
              <span className="star-fill" style={{ width: `${fill}%` }}><StarIcon size={size} /></span>
            </span>
          );
        })}
      </span>
      {interactive && (
        <span className="star-rating-hits">
          {Array.from({ length: 10 }, (_, index) => {
            const next = (index + 1) * 10;
            const half = (index + 1) / 2;
            return (
              <button
                key={next}
                type="button"
                aria-label={`${label}: ${half} star${half === 1 ? "" : "s"}`}
                aria-pressed={clamped === next}
                title={`${half} star${half === 1 ? "" : "s"}`}
                onMouseEnter={() => setHover(next)}
                onMouseLeave={() => setHover(null)}
                onFocus={() => setHover(next)}
                onBlur={() => setHover(null)}
                onClick={(event) => {
                  event.stopPropagation();
                  onChange?.(clamped === next ? 0 : next);
                }}
              />
            );
          })}
        </span>
      )}
    </span>
  );
}
