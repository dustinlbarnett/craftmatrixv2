import { create } from "qrcode";
import css from "./QrCode.module.css";

/** A QR code, dark on light in every theme because scanners need that. */
export function QrCode({ text, label }: { text: string; label: string }) {
  const { size, data } = create(text, { errorCorrectionLevel: "M" }).modules;
  let path = "";
  data.forEach((on, i) => {
    if (on) path += `M${i % size} ${Math.floor(i / size)}h1v1h-1z`;
  });
  return (
    <figure className={css.figure}>
      <svg role="img" aria-label={label} viewBox={`-3 -3 ${size + 6} ${size + 6}`} className={css.code}><path d={path} /></svg>
      <figcaption>{label}</figcaption>
    </figure>
  );
}
