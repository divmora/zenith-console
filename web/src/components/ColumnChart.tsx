// A single-series column chart in SVG (no inline styles: the CSP allows
// none). Every chart on a page shares the hovered day, so one readout line
// explains them all.
import { cn } from "@/lib/utils";

export interface Point {
  label: string; // the x value (a day)
  value: number;
}

const W = 640;
const H = 150;
const PAD = { top: 10, right: 8, bottom: 22, left: 44 };

function niceMax(v: number): number {
  if (v <= 0) return 1;
  const p = 10 ** Math.floor(Math.log10(v));
  for (const m of [1, 2, 2.5, 5, 10]) if (m * p >= v) return m * p;
  return 10 * p;
}

// A column with a 4px rounded top and a square base.
function column(x: number, y: number, w: number, h: number): string {
  const r = Math.min(4, w / 2, h);
  return `M${x},${y + h}V${y + r}Q${x},${y} ${x + r},${y}H${x + w - r}Q${x + w},${y} ${x + w},${y + r}V${y + h}Z`;
}

export function ColumnChart({
  title,
  points,
  format,
  max,
  hovered,
  onHover,
}: {
  title: string;
  points: Point[];
  format: (v: number) => string;
  max?: number; // share a scale across small multiples
  hovered: number | null;
  onHover: (i: number | null) => void;
}) {
  const top = niceMax(max ?? Math.max(0, ...points.map((p) => p.value)));
  const plotW = W - PAD.left - PAD.right;
  const plotH = H - PAD.top - PAD.bottom;
  const slot = plotW / Math.max(points.length, 1);
  const bar = Math.min(24, Math.max(1, slot - 2)); // <=24px thick, 2px surface gap
  const y = (v: number) => PAD.top + plotH - (v / top) * plotH;
  const ticks = [0, top / 2, top];
  const labelAt = new Set([0, Math.floor((points.length - 1) / 2), points.length - 1]);
  return (
    <figure className="rounded-lg border bg-card p-3">
      <figcaption className="mb-1 text-sm font-medium">{title}</figcaption>
      <svg viewBox={`0 0 ${W} ${H}`} className="h-auto w-full" role="img" aria-label={title} onMouseLeave={() => onHover(null)}>
        {ticks.map((t) => (
          <g key={t}>
            <line x1={PAD.left} x2={W - PAD.right} y1={y(t)} y2={y(t)} className={t === 0 ? "stroke-[var(--chart-axis)]" : "stroke-[var(--chart-grid)]"} strokeWidth={1} />
            <text x={PAD.left - 6} y={y(t)} dy="0.32em" textAnchor="end" className="fill-muted-foreground text-[10px]">
              {format(t)}
            </text>
          </g>
        ))}
        {points.map((p, i) => {
          const x = PAD.left + i * slot + (slot - bar) / 2;
          const h = Math.max(0, y(0) - y(p.value));
          return (
            <g key={p.label}>
              {h > 0 && <path d={column(x, y(p.value), bar, h)} className={cn("fill-[var(--chart-1)]", hovered !== null && hovered !== i && "opacity-40")} />}
              {labelAt.has(i) && (
                <text x={PAD.left + i * slot + slot / 2} y={H - 6} textAnchor="middle" className="fill-muted-foreground text-[10px]">
                  {p.label}
                </text>
              )}
              {/* The hit target is the whole day's slot, not just the bar. */}
              <rect x={PAD.left + i * slot} y={PAD.top} width={slot} height={plotH} className="fill-transparent" onMouseEnter={() => onHover(i)}>
                <title>{`${p.label}: ${format(p.value)}`}</title>
              </rect>
            </g>
          );
        })}
      </svg>
    </figure>
  );
}
