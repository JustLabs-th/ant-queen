"use client";
import { useState } from "react";

/** Copies a value and says whether that worked, because the clipboard can be refused. */
export function CopyButton({ value, label }: { value: string; label: string }) {
  const [result, setResult] = useState("");
  return (
    <button
      type="button"
      aria-label={label}
      onClick={async () => {
        try {
          await navigator.clipboard.writeText(value);
          setResult("Copied");
        } catch {
          setResult("Select and copy it by hand");
        }
      }}
    >
      <span role="status">{result || "Copy"}</span>
    </button>
  );
}
