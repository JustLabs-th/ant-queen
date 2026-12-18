/** One minute-sample of a monitored machine or model replica, as the infrastructure controller reports it. */
export type HistoryPoint = {
  at: string;
  status: string;
  cpu_pct: number | null;
  memory_pct: number | null;
  gpu_pct: number | null;
  temperature_c: number | null;
  running_requests: number | null;
  waiting_requests: number | null;
  kv_cache_ratio: number | null;
  generated_tokens_total: number | null;
  in_flight: number | null;
};
export type Metric = Exclude<keyof HistoryPoint, "at" | "status">;

/** Readings further apart than this are drawn as a gap, not joined (two missed one-minute samples). */
export const GAP_MS = 120_000;

/** A metric's values in the unit people read: the KV cache ratio becomes a percentage. Unknown stays null. */
export function metricValues(points: HistoryPoint[], key: Metric): (number | null)[] {
  return points.map((p) =>
    p[key] == null ? null : Number(p[key]) * (key === "kv_cache_ratio" ? 100 : 1),
  );
}

/** The newest reading (null when the engine did not report it) and the highest known reading. */
export function summarize(values: (number | null)[]) {
  const known = values.filter((v): v is number => v !== null);
  return {
    latest: values.length ? values[values.length - 1] : null,
    peak: known.length ? Math.max(...known) : null,
    readings: known.length,
  };
}

/** The top of a chart axis: the next 1, 2, 2.5, 5 or 10 times a power of ten at or above the value. */
export function axisMax(value: number): number {
  if (!(value > 1)) return 1;
  const power = 10 ** Math.floor(Math.log10(value));
  const step = [1, 2, 2.5, 5, 10].find((s) => s * power >= value) ?? 10;
  return step * power;
}
