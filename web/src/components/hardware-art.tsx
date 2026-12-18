import spark from "@/assets/hardware/dgx-spark.png";
import rtx from "@/assets/hardware/rtx.png";

export type HardwareKind = "gb10" | "nvidia" | "auto";

/** The machine's picture: a DGX Spark or an RTX card. Hardware not detected yet gets a plain chassis. */
export function HardwareArt({ kind }: { kind: HardwareKind }) {
  const photo = kind === "gb10" ? spark : kind === "nvidia" ? rtx : null;
  if (photo)
    // eslint-disable-next-line @next/next/no-img-element -- fixed local photos, already sized
    return (
      <img
        className="hardware-art"
        src={photo.src}
        width={photo.width}
        height={photo.height}
        alt=""
      />
    );
  return (
    <svg viewBox="0 0 120 80" className="hardware-art" aria-hidden="true">
      <rect
        x="12"
        y="20"
        width="96"
        height="40"
        rx="5"
        fill="#9aa1a5"
        opacity="0.35"
        stroke="#6f777b"
        strokeWidth="1.2"
      />
      <rect x="20" y="28" width="52" height="6" rx="2" fill="#6f777b" opacity="0.7" />
      <rect x="20" y="40" width="52" height="6" rx="2" fill="#6f777b" opacity="0.7" />
      <circle cx="92" cy="34" r="3" fill="var(--resin)" />
    </svg>
  );
}
