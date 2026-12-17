"use client";

import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { ErrorNote } from "./ui";

export type PlacementDraft = {
  alias: string;
  model: string;
  declared_context_tokens: number;
  engine: string;
  prompt_tokens: number;
  output_tokens: number;
  concurrency: number;
  weights_mib: number;
  runtime_mib: number;
  reserve_percent: number;
  kv_mode: string;
  layers: number;
  kv_heads: number;
  head_dimension: number;
  kv_element_bytes: number;
  kv_bytes_per_token: number;
};
type Candidate = {
  node: string;
  device: string;
  node_state: string;
  memory_status: string;
  placement_status: string;
  engine_evidence: string;
  budget_mib?: number;
  remaining_mib?: number;
};
type Profile = {
  id: string;
  node: string;
  pool: string;
  engine: string;
  registered: boolean;
  can_start: boolean;
  can_stop: boolean;
  max_in_flight: number;
};
type Review = {
  schema_version: 1;
  profile: Profile;
  model: { alias?: string; model: string };
  estimate: { required_mib: number; context_tokens: number };
  candidate?: Candidate;
  workload_status: string;
  eligible: boolean;
  reasons: string[];
  warnings: string[];
  reviewed_at: number;
  expires_at: number;
  revision?: string;
  registered: boolean;
  state: string;
};
type Props = {
  owner: boolean;
  draft: PlacementDraft;
  candidates: Candidate[];
  inventoryAvailable: boolean;
  inventoryTruncated: boolean;
  workloadStatus: string;
  onBusyChange: (busy: boolean) => void;
};
const endpoint = "/infrastructure/deployment-wizard/";
const mib = (n?: number) => (n == null ? "Unknown" : n.toLocaleString() + " MiB");

export function DeploymentWizard(props: Props) {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [finished, setFinished] = useState(false);
  const eligible =
    props.inventoryAvailable &&
    !props.inventoryTruncated &&
    props.workloadStatus === "within_declared_limits";
  const candidates = eligible
    ? props.candidates.filter(
        (c) =>
          c.node_state === "available" &&
          c.memory_status === "fit" &&
          c.placement_status !== "blocked",
      )
    : [];
  function changeBusy(value: boolean) {
    setBusy(value);
    props.onBusyChange(value);
  }
  return (
    <section aria-label="Model deployment wizard">
      <h3>Model deployment wizard</h3>
      <p className="hint">
        Prepare an existing operator-owned profile from this placement estimate. Registration
        creates drained membership only; deployment and routing activation remain separate
        operations.
      </p>
      {candidates.length === 0 ? (
        <p className="hint">
          No reviewable memory-fit placement. Calculate a plan with fresh, complete inventory and
          known model limits.
        </p>
      ) : (
        <>
          <div className="actions">
            <button type="button" disabled={busy || finished} onClick={() => setOpen((v) => !v)}>
              {open ? "Close deployment wizard" : "Open deployment wizard"}
            </button>
          </div>
          {open && (
            <Wizard
              {...props}
              candidates={candidates}
              onBusyChange={changeBusy}
              onRegistered={() => setFinished(true)}
            />
          )}
        </>
      )}
    </section>
  );
}

function Wizard({
  owner,
  draft,
  candidates,
  onBusyChange,
  onRegistered,
}: Props & { onRegistered: () => void }) {
  const [profiles, setProfiles] = useState<Profile[] | null>(null);
  const [enabled, setEnabled] = useState(false);
  const [reload, setReload] = useState(0);
  const [candidateIndex, setCandidateIndex] = useState("");
  const [profileID, setProfileID] = useState("");
  const [review, setReview] = useState<Review | null>(null);
  const [ack, setAck] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [registered, setRegistered] = useState("");
  const [registrationUncertain, setRegistrationUncertain] = useState(false);
  useEffect(() => {
    const c = new AbortController();
    setProfiles(null);
    setReview(null);
    setAck(false);
    setProfileID("");
    setError("");
    void api<{ enabled: boolean; profiles: Profile[] }>("/infrastructure/deployment-profiles", {
      signal: c.signal,
    })
      .then((value) => {
        if (c.signal.aborted) return;
        if (!Array.isArray(value.profiles))
          throw new Error("Deployment profile inventory unavailable.");
        setEnabled(value.enabled);
        setProfiles(value.profiles);
        setRegistrationUncertain(false);
      })
      .catch((e) => {
        if (!c.signal.aborted) setError(String(e));
      });
    return () => c.abort();
  }, [reload]);
  const candidate = candidateIndex === "" ? undefined : candidates[Number(candidateIndex)];
  const matching =
    profiles?.filter(
      (p) => !p.registered && p.node === candidate?.node && p.engine === draft.engine,
    ) ?? [];
  const selected = matching.find((p) => p.id === profileID);

  function reset() {
    setReview(null);
    setAck(false);
    setError("");
  }

  async function execute(register: boolean) {
    if (
      !candidate ||
      !selected ||
      busy ||
      registered ||
      registrationUncertain ||
      (register && (!owner || !review?.eligible || !review.revision || !ack))
    )
      return;
    const body = {
      placement: draft,
      profile_id: selected.id,
      node: candidate.node,
      device: candidate.device,
      ...(register && review
        ? { reviewed_at: review.reviewed_at, revision: review.revision, acknowledge: true }
        : {}),
    };
    setBusy(true);
    onBusyChange(true);
    reset();
    try {
      const result = await api<Review>(endpoint + (register ? "register" : "preview"), {
        method: "POST",
        body: JSON.stringify(body),
      });
      if (
        result.schema_version !== 1 ||
        !Array.isArray(result.reasons) ||
        !Array.isArray(result.warnings) ||
        !result.profile ||
        !result.estimate ||
        result.profile.id !== selected.id ||
        result.profile.node !== candidate.node ||
        result.profile.engine !== draft.engine
      )
        throw new Error("Unsupported or mismatched deployment review.");
      if (register) {
        if (!result.registered || result.state !== "drained")
          throw new Error("Registration result is uncertain.");
        setRegistered(result.profile.id);
        onRegistered();
      } else {
        if (
          result.eligible &&
          (!result.revision || !result.expires_at || !result.reviewed_at || !result.candidate)
        )
          throw new Error("Incomplete deployment review.");
        setReview(result);
      }
    } catch (e) {
      setError(String(e));
      if (register) setRegistrationUncertain(true);
    } finally {
      setBusy(false);
      onBusyChange(false);
    }
  }
  if (registered)
    return (
      <p role="status" className="notice">
        Profile {registered} registered as drained. No model started and no traffic enabled. Use the
        existing replica controls for separate lifecycle operations after verification.
      </p>
    );
  const rows: [string, string][] = review
    ? [
        ["Profile / pool", review.profile.id + " / " + review.profile.pool],
        [
          "Node / device / engine",
          review.profile.node +
            " / " +
            (review.candidate?.device ?? "Unknown") +
            " / " +
            review.profile.engine,
        ],
        [
          "Model / estimated required memory",
          (review.model.alias || review.model.model) + " / " + mib(review.estimate.required_mib),
        ],
        [
          "Fresh memory budget / remaining",
          mib(review.candidate?.budget_mib) + " / " + mib(review.candidate?.remaining_mib),
        ],
        [
          "Engine evidence / existing request cap",
          (review.candidate?.engine_evidence ?? "Unknown") +
            " / " +
            (review.profile.max_in_flight || "Not set"),
        ],
        [
          "Lifecycle permissions",
          "Start: " +
            (review.profile.can_start ? "available" : "external operator") +
            " · Stop: " +
            (review.profile.can_stop ? "available" : "external operator"),
        ],
      ]
    : [];
  return (
    <div className="stack">
      {!owner && <p className="hint">Admin preview only. An Owner must confirm registration.</p>}
      <ErrorNote error={error} />
      {registrationUncertain && (
        <p role="status" className="notice">
          Registration was not confirmed. Refresh profiles before attempting another review; a
          request may have been accepted.
        </p>
      )}
      <div className="actions">
        <button type="button" disabled={busy} onClick={() => setReload((v) => v + 1)}>
          Refresh deployment profiles
        </button>
      </div>
      {profiles && !enabled && (
        <p className="hint">
          Deployment registry is disabled. Configure operator-owned profiles on the controller
          first.
        </p>
      )}
      {profiles && enabled && (
        <>
          <div className="form-pair">
            <label className="field">
              Placement candidate
              <select
                aria-label="Placement candidate"
                disabled={busy}
                value={candidateIndex}
                onChange={(e) => {
                  setCandidateIndex(e.target.value);
                  setProfileID("");
                  reset();
                }}
              >
                <option value="">Choose node and memory device</option>
                {candidates.map((c, i) => (
                  <option value={String(i)} key={c.node + "/" + c.device}>
                    {c.node} · {c.device} · {mib(c.remaining_mib)} remaining
                  </option>
                ))}
              </select>
            </label>
            <label className="field">
              Deployment profile
              <select
                aria-label="Deployment profile"
                disabled={busy || !candidate}
                value={profileID}
                onChange={(e) => {
                  setProfileID(e.target.value);
                  reset();
                }}
              >
                <option value="">Choose an unregistered profile</option>
                {matching.map((p) => (
                  <option value={p.id} key={p.id}>
                    {p.id} · pool {p.pool} · {p.engine}
                  </option>
                ))}
              </select>
            </label>
          </div>
          {candidate && matching.length === 0 && (
            <p className="hint">
              No unregistered operator profile matches this node and engine. Configure one on the
              controller; the wizard cannot create scripts or engine endpoints.
            </p>
          )}
          <div className="actions">
            <button
              type="button"
              disabled={!selected || busy || registrationUncertain}
              onClick={() => void execute(false)}
            >
              {busy ? "Checking…" : "Preview deployment registration"}
            </button>
          </div>
        </>
      )}
      {review && (
        <section aria-label="Deployment review" className="stack">
          <h4>
            {review.eligible ? "Review eligible for drained registration" : "Registration blocked"}
          </h4>
          <div className="table-scroll">
            <table aria-label="Deployment review details">
              <tbody>
                {rows.map(([label, value]) => (
                  <tr key={label}>
                    <td>{label}</td>
                    <td>
                      <strong>{value}</strong>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {review.reasons.length > 0 && (
            <ul>
              {review.reasons.map((reason) => (
                <li key={reason}>{reason}</li>
              ))}
            </ul>
          )}
          <ul>
            {review.warnings.map((warning) => (
              <li key={warning}>{warning}</li>
            ))}
          </ul>
          {review.eligible && (
            <p className="hint">
              Review expires at {new Date(review.expires_at * 1000).toLocaleTimeString()}.
              Confirmation checks fresh telemetry again; this is not a capacity reservation.
            </p>
          )}
          {review.eligible && owner && (
            <>
              <label>
                <input
                  type="checkbox"
                  checked={ack}
                  disabled={busy}
                  onChange={(e) => setAck(e.target.checked)}
                />{" "}
                I verified the operator-owned profile configuration, engine and intended
                model/device. Register drained only; do not start or enable traffic.
              </label>
              <div className="actions">
                <button
                  className="primary"
                  type="button"
                  disabled={!ack || busy}
                  onClick={() => void execute(true)}
                >
                  Register as drained
                </button>
              </div>
            </>
          )}
        </section>
      )}
    </div>
  );
}
