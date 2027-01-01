import { Upload, type DetailedError } from "tus-js-client";
import { csrfHeader, type Schema } from "@/api";
import { forgetTransfer, startTransfer, transferAt, transferNews, updateTransfer, useTransfer } from "@/lib/transfers";

export const hint = "You can use the rest of the console meanwhile, but closing it stops the upload. If the connection drops, it goes on where it stopped.";

type Target = { upload_url: string | null; received_bytes?: number };

// Uploads go on while the person looks at other screens, so they do not belong to one.
const uploads = new Map<string, Upload>();

/** Sends an archive in pieces. After an interruption it goes on where it stopped. */
function start(place: string, file: File, to: Target, page: string) {
  transferAt(place)?.stop();
  const tus = new Upload(file, {
    uploadUrl: new URL(to.upload_url!, location.origin).toString(),
    headers: csrfHeader(),
    // Reverse proxies often limit one request, and a piece is all that has to be sent again.
    chunkSize: 32 * 1024 * 1024,
    retryDelays: [0, 1_000, 3_000, 5_000, 10_000, 30_000],
    storeFingerprintForResuming: false,
    onProgress: (sent) => { if (uploads.get(place) === tus) updateTransfer(place, { sent }); },
    onSuccess: () => {
      if (uploads.get(place) !== tus) return;
      uploads.delete(place);
      updateTransfer(place, { state: "sent", sent: file.size, error: null });
      transferNews({ tone: "good", text: `${file.name} is uploaded.`, page, link: "Go on" });
    },
    onError: (error) => {
      if (uploads.get(place) !== tus) return;
      const why = reason(error);
      updateTransfer(place, { state: "paused", error: why });
      transferNews({ tone: "bad", text: `The upload of ${file.name} is paused. ${why}`, page, link: "Open the page" });
    },
  });
  uploads.set(place, tus);
  const stop = () => {
    if (uploads.get(place) === tus) uploads.delete(place);
    void tus.abort();
    forgetTransfer(place);
  };
  startTransfer(place, { name: file.name, size: file.size, sent: to.received_bytes ?? 0, state: "sending", error: null, page, stop });
  tus.start();
}

/** The archive that is sent from one place. `page` is where the person goes on once it has arrived. */
export function useUpload(place: string) {
  return {
    now: useTransfer(place),
    send: (file: File, to: Target, page: string) => start(place, file, to, page),
    pause: () => {
      void uploads.get(place)?.abort();
      updateTransfer(place, { state: "paused", error: null });
    },
    resume: () => {
      updateTransfer(place, { state: "sending", error: null });
      uploads.get(place)?.start();
    },
  };
}

function reason(error: Error | DetailedError): string {
  const response = "originalResponse" in error ? error.originalResponse : null;
  try {
    return (JSON.parse(response?.getBody() ?? "") as Schema["Error"]).message;
  } catch {
    return "The connection was lost. Resume when you are back online.";
  }
}
