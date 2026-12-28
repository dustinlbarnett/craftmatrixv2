import { useEffect, useRef, useState } from "react";
import { Upload, type DetailedError } from "tus-js-client";
import { csrfHeader, type Schema } from "@/api";

type Target = { upload_url: string | null; received_bytes?: number };

export type UploadState = { state: "idle" | "sending" | "paused" | "sent"; sent: number; error: string | null };
const start: UploadState = { state: "idle", sent: 0, error: null };

/** Sends an archive in pieces. After an interruption it goes on where it stopped. */
export function useUpload() {
  const [progress, setProgress] = useState(start);
  const upload = useRef<Upload | null>(null);
  useEffect(() => () => void upload.current?.abort(), []);

  function send(file: File, to: Target) {
    void upload.current?.abort();
    const tus = new Upload(file, {
      uploadUrl: new URL(to.upload_url!, location.origin).toString(),
      headers: csrfHeader(),
      // Reverse proxies often limit one request, and a piece is all that has to be sent again.
      chunkSize: 32 * 1024 * 1024,
      retryDelays: [0, 1_000, 3_000, 5_000, 10_000, 30_000],
      storeFingerprintForResuming: false,
      onProgress: (sent) => setProgress((p) => ({ ...p, sent })),
      onSuccess: () => setProgress({ state: "sent", sent: file.size, error: null }),
      onError: (error) => setProgress((p) => ({ ...p, state: "paused", error: reason(error) })),
    });
    upload.current = tus;
    setProgress({ state: "sending", sent: to.received_bytes ?? 0, error: null });
    tus.start();
  }
  function pause() {
    void upload.current?.abort();
    setProgress((p) => ({ ...p, state: "paused", error: null }));
  }
  function resume() {
    upload.current?.start();
    setProgress((p) => ({ ...p, state: "sending", error: null }));
  }
  return { ...progress, send, pause, resume };
}

function reason(error: Error | DetailedError): string {
  const response = "originalResponse" in error ? error.originalResponse : null;
  try {
    return (JSON.parse(response?.getBody() ?? "") as Schema["Error"]).message;
  } catch {
    return "The connection was lost. Resume when you are back online.";
  }
}
