import { ApiError, csrfHeader, failure } from "./client";
import type { paths } from "./schema";

/** Proxies often limit the size of one request. Cloudflare takes at most 100 MB. */
export const pieceSize = 32 * 1024 * 1024;

/** Waits before a piece is sent again after a lost connection. The control plane keeps an upload for 2 minutes. */
const pauses = [1_000, 3_000, 5_000, 10_000, 30_000];

type FileBody = { content: { "application/octet-stream": string } };
type Takes<M extends "post" | "put"> = { [P in keyof paths]: paths[P] extends Record<M, { requestBody: FileBody }> ? P : never }[keyof paths];
type Answers<P extends keyof paths, M extends "post" | "put"> = paths[P] extends Record<M, { responses: infer R }>
  ? { [S in keyof R]: S extends 200 | 201 ? (R[S] extends { content: { "application/json": infer T } } ? T : never) : never }[keyof R]
  : never;

type Options = {
  path?: Record<string, string>;
  query?: Record<string, string>;
  /** Gets the number of bytes that were sent. */
  onProgress?: (sent: number) => void;
  signal?: AbortSignal;
};

export const postFile = <P extends Takes<"post">>(path: P, file: Blob, options: Options) => send("POST", path, file, options) as Promise<Answers<P, "post">>;
export const putFile = <P extends Takes<"put">>(path: P, file: Blob, options: Options) => send("PUT", path, file, options) as Promise<Answers<P, "put">>;

/** Sends a file as it is, and a large one in pieces. The last piece gets the answer. */
async function send(method: string, path: string, file: Blob, { path: names = {}, query, onProgress, signal }: Options): Promise<unknown> {
  const url = `/api/v1${path.replace(/\{(\w+)\}/g, (_, name: string) => encodeURIComponent(names[name]!))}?${new URLSearchParams(query)}`;
  if (file.size <= pieceSize) return (await request(method, url, file, {}, onProgress, signal)).data;
  // Not crypto.randomUUID, which browsers only have with a certificate they trust.
  const id = [...crypto.getRandomValues(new Uint8Array(16))].map((b) => b.toString(16).padStart(2, "0")).join("").replace(/^(.{8})(.{4})(.{4})(.{4})/, "$1-$2-$3-$4-");
  for (let from = 0, failed = 0; ;) {
    const piece = file.slice(from, from + pieceSize);
    try {
      const headers = { "Upload-Id": id, "Upload-Offset": String(from), "Upload-Length": String(file.size) };
      const { status, data } = await request(method, url, piece, headers, (sent) => onProgress?.(from + sent), signal);
      if (status !== 202) return data;
      // At the end, empty pieces wait until the control plane is done with the file.
      from += piece.size;
      failed = 0;
    } catch (error) {
      const pause = pauses[failed++];
      if (pause === undefined || signal?.aborted || !(error instanceof ApiError) || !canRepeat(error)) throw error;
      await new Promise<unknown>((done) => {
        setTimeout(done, pause);
        signal?.addEventListener("abort", done, { once: true });
      });
      if (signal?.aborted) throw error;
    }
  }
}

/** Whether the connection is at fault, or a proxy that has no answer from the control plane. */
const canRepeat = (error: ApiError) => error.code === "network" || (error.code === "internal" && error.status > 500);

// Unlike fetch, this reports how far it is.
function request(method: string, url: string, body: Blob, headers: Record<string, string>, onProgress?: (sent: number) => void, signal?: AbortSignal): Promise<{ status: number; data: unknown }> {
  return new Promise((done, fail) => {
    const lost = () => fail(new ApiError("network", "The connection was lost."));
    if (signal?.aborted) return lost();
    const r = new XMLHttpRequest();
    const abort = () => r.abort();
    signal?.addEventListener("abort", abort);
    r.onloadend = () => signal?.removeEventListener("abort", abort);
    r.open(method, url);
    r.setRequestHeader("Content-Type", "application/octet-stream");
    for (const [name, value] of Object.entries({ ...csrfHeader(), ...headers })) r.setRequestHeader(name, value);
    if (onProgress) r.upload.onprogress = (e) => onProgress(e.loaded);
    r.onload = () => {
      let data: unknown;
      try { data = JSON.parse(r.responseText); } catch { /* from a proxy, or empty */ }
      if (r.status < 300) done({ status: r.status, data });
      else fail(failure(r.status, data, Number(r.getResponseHeader("Retry-After")), url));
    };
    r.onerror = r.onabort = lost;
    r.send(body);
  });
}
