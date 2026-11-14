// Locale-aware formatting. Every date and number on screen goes through these helpers so the
// console follows the viewer's language settings instead of hard-coded formats.
const locale = () => (typeof navigator === "undefined" ? "en-US" : navigator.language || "en-US");

const cache = new Map<string, Intl.DateTimeFormat | Intl.NumberFormat>();
function dateFormat(options: Intl.DateTimeFormatOptions) {
  const key = `d:${locale()}:${JSON.stringify(options)}`;
  let f = cache.get(key) as Intl.DateTimeFormat | undefined;
  if (!f) cache.set(key, (f = new Intl.DateTimeFormat(locale(), options)));
  return f;
}
function numberFormat(options: Intl.NumberFormatOptions = {}) {
  const key = `n:${locale()}:${JSON.stringify(options)}`;
  let f = cache.get(key) as Intl.NumberFormat | undefined;
  if (!f) cache.set(key, (f = new Intl.NumberFormat(locale(), options)));
  return f;
}

export const formatNumber = (n: number | null | undefined) =>
  n == null ? "—" : numberFormat().format(n);
export const formatPercent = (ratio: number) =>
  numberFormat({ style: "percent", maximumFractionDigits: 1 }).format(ratio);

/** Date and time, e.g. "14 Nov 2026, 14:02:11". */
export const formatDateTime = (value: string | number | Date) =>
  dateFormat({ dateStyle: "medium", timeStyle: "medium" }).format(new Date(value));
/** Time only, e.g. "14:02:11". */
export const formatTime = (value: string | number | Date) =>
  dateFormat({ timeStyle: "medium" }).format(new Date(value));
/** Short date, e.g. "14 Nov". */
export const formatDay = (value: string | number | Date) =>
  dateFormat({ month: "short", day: "numeric" }).format(new Date(value));
/** Time if the value is today, otherwise date and time. */
export function formatWhen(value: string | number | Date) {
  const d = new Date(value);
  return d.toDateString() === new Date().toDateString() ? formatTime(d) : formatDateTime(d);
}

export const money = (micro: number) =>
  numberFormat({ style: "currency", currency: "USD", maximumFractionDigits: 6 }).format(
    micro / 1_000_000,
  );

export const milliseconds = (n: number | null | undefined) =>
  n == null
    ? "—"
    : n >= 1000
      ? `${numberFormat({ minimumFractionDigits: 2, maximumFractionDigits: 2 }).format(n / 1000)} s`
      : `${formatNumber(Math.round(n))} ms`;

/** "1 error", "3 errors". */
export const plural = (n: number, one: string, many = `${one}s`) =>
  `${formatNumber(n)} ${n === 1 ? one : many}`;
