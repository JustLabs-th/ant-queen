export type LifecycleQualification = {
  replica: string;
  state: "pending" | "checking" | "passed" | "failed" | "cancelled";
  reason?: string;
  requested_at: string;
  finished_at?: string;
};

export function LifecycleQualificationStatus({ value }: { value: LifecycleQualification }) {
  const waiting = value.state === "pending" || value.state === "checking";
  return (
    <section className="stack" aria-label="Lifecycle qualification">
      <h4>Compatibility qualification</h4>
      <p>
        {value.replica}: {value.state}
      </p>
      {waiting && (
        <p className="notice">
          Replica remains drained; no new inference traffic or capacity added.
        </p>
      )}
      {value.reason && <p className="hint">{value.reason}</p>}
      {value.finished_at && (
        <p className="hint">Finished: {new Date(value.finished_at).toLocaleString()}</p>
      )}
    </section>
  );
}
