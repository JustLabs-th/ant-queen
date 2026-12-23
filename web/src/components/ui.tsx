"use client";
import { useEffect, useId, useRef, type ReactNode } from "react";

const tone: Record<string, string> = {
  completed: "ok",
  failed: "bad",
  rejected: "bad",
  running: "run",
  incomplete: "mute",
  interrupted: "mute",
  online: "ok",
  degraded: "run",
  offline: "bad",
  stale: "run",
};
export function StatusPill({ state, label }: { state: string; label?: string }) {
  return <span className={`pill ${tone[state] ?? "mute"}`}>{label ?? sentence(state)}</span>;
}
/** A number with its unit, or a dash when the engine did not report it. */
export const number = (value: number | null, unit = "") =>
  value == null ? "—" : value.toLocaleString(undefined, { maximumFractionDigits: 1 }) + unit;
export const sentence = (s: string) => (s ? s[0].toUpperCase() + s.slice(1).replace(/_/g, " ") : s);

export function Empty({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <div className="empty">
      <h3>{title}</h3>
      {children ? <div>{children}</div> : null}
    </div>
  );
}

export function ErrorNote({ error }: { error: string }) {
  if (!error) return null;
  return (
    <p role="alert" className="error">
      {error}
    </p>
  );
}

export function PanelHeading({
  title,
  description,
  details,
  children,
  level = 2,
}: {
  title: string;
  description?: ReactNode;
  /** What the section does and does not do, kept out of the way until asked for. */
  details?: ReactNode;
  children?: ReactNode;
  level?: 2 | 3;
}) {
  const H = level === 2 ? "h2" : "h3";
  return (
    <div className="panel-heading">
      <div>
        <H>{title}</H>
        {description ? <p>{description}</p> : null}
        {details ? (
          <details className="fine-print">
            <summary>What this does and does not do</summary>
            <p>{details}</p>
          </details>
        ) : null}
      </div>
      {children ? <div className="actions">{children}</div> : null}
    </div>
  );
}

/** A modal confirmation for actions that cannot be undone. */
export function ConfirmDialog({
  title,
  children,
  confirmLabel,
  busy,
  confirmDisabled,
  onConfirm,
  onCancel,
  cancelLabel = "Cancel",
}: {
  title: string;
  children: ReactNode;
  confirmLabel: string;
  cancelLabel?: string;
  busy?: boolean;
  confirmDisabled?: boolean;
  onConfirm: () => void;
  onCancel: () => void;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const el = ref.current;
    el?.showModal();
    return () => el?.close();
  }, []);
  return (
    <dialog
      ref={ref}
      className="confirm"
      aria-labelledby="confirm-title"
      onCancel={(e) => {
        e.preventDefault();
        onCancel();
      }}
    >
      <h2 id="confirm-title">{title}</h2>
      <div className="confirm-body">{children}</div>
      <div className="confirm-actions">
        <button type="button" onClick={onCancel} autoFocus>
          {cancelLabel}
        </button>
        <button
          type="button"
          className="danger"
          disabled={busy || confirmDisabled}
          onClick={onConfirm}
        >
          {busy ? "Working…" : confirmLabel}
        </button>
      </div>
    </dialog>
  );
}

/**
 * A dialog for a form or a short task: a title, a body that scrolls and a footer for the actions.
 * Escape and the close button call onClose; while busy neither does, so work in progress is not dropped.
 * Put errors inside the body, because the page behind the dialog is covered.
 */
export function Modal({
  title,
  description,
  children,
  footer,
  busy,
  onClose,
}: {
  title: string;
  description?: ReactNode;
  children: ReactNode;
  footer?: ReactNode;
  busy?: boolean;
  onClose: () => void;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  useEffect(() => {
    const el = ref.current;
    el?.showModal();
    return () => el?.close();
  }, []);
  return (
    <dialog
      ref={ref}
      className="modal"
      aria-labelledby={titleId}
      onCancel={(e) => {
        e.preventDefault();
        if (!busy) onClose();
      }}
    >
      <header className="modal-heading">
        <div>
          <h2 id={titleId}>{title}</h2>
          {description ? <p>{description}</p> : null}
        </div>
        <button type="button" aria-label="Close" disabled={busy} onClick={onClose}>
          <CloseIcon />
        </button>
      </header>
      <div className="modal-body">{children}</div>
      {footer ? <footer className="modal-actions">{footer}</footer> : null}
    </dialog>
  );
}

export function CloseIcon() {
  return (
    <svg width="16" height="16" viewBox="0 0 16 16" aria-hidden="true">
      <path
        d="M3 3 13 13M13 3 3 13"
        stroke="currentColor"
        strokeWidth="1.6"
        strokeLinecap="round"
        fill="none"
      />
    </svg>
  );
}
