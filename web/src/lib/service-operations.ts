// How the console words a start, stop or restart that Queen sent to a machine. Only steps the
// controller recorded are shown; there is no estimated percentage.

export type ServiceReport = {
  unit: string;
  state: string;
  pid: number;
  revision?: string;
  gpus: string[];
  other_gpus: string[];
  observed_at: string;
};
export type ServiceOperation = {
  id: string;
  source: string;
  action: string;
  replica: string;
  node: string;
  pool: string;
  state: string;
  message?: string;
  created_at: string;
  updated_at: string;
  finished_at?: string;
  report?: ServiceReport;
};

const labels: Record<string, string> = {
  accepted: "Accepted",
  checking: "Checking the service",
  stopping: "Stopping",
  starting: "Starting",
  waiting_for_engine: "Waiting for engine",
  verifying_placement: "Checking model and GPUs",
  unknown: "Outcome unknown",
  succeeded: "Done",
  failed: "Failed",
  closed: "Closed by an owner",
};
export const operationLabel = (state: string) => labels[state] ?? "Unknown step";

const finished = ["succeeded", "failed", "closed"];
export const isFinished = (operation: ServiceOperation) => finished.includes(operation.state);

/** Colour follows the outcome; a step that is still running is neither good nor bad. */
export const operationTone = (state: string) =>
  state === "succeeded" ? "completed" : state === "failed" ? "failed" : "running";

/** A controller message as a sentence, with the names inside it untouched. */
export const asSentence = (message: string) => message.charAt(0).toUpperCase() + message.slice(1);

/** How long it took, or has taken so far. */
export function duration(operation: ServiceOperation, now: number) {
  const end = operation.finished_at ? Date.parse(operation.finished_at) : now;
  const seconds = Math.max(0, Math.round((end - Date.parse(operation.created_at)) / 1000));
  const minutes = Math.floor(seconds / 60);
  return minutes ? `${minutes} min ${seconds % 60} s` : `${seconds} s`;
}

/**
 * Names one intent, so that a click repeated after a lost answer is recognised as the same request.
 * crypto.randomUUID is missing on a console served over plain HTTP, getRandomValues is not.
 */
export const newRequestKey = () =>
  Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) =>
    b.toString(16).padStart(2, "0"),
  ).join("");
