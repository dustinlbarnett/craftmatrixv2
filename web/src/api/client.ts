import createClient from "openapi-fetch";
import type { components, paths } from "./schema";

export type Schema = components["schemas"];
type ErrorBody = Schema["Error"];
export type ErrorCode = ErrorBody["code"] | "network";

export class ApiError extends Error {
  constructor(readonly code: ErrorCode, message: string, readonly status = 0, readonly retryAfter: number | null = null) {
    super(message);
  }
}

let csrf = "";
export function setCsrf(token: string) {
  csrf = token;
}
export const csrfHeader = () => ({ "X-CSRF-Token": csrf });

let onSignedOut = () => {};
/** Runs when the server no longer accepts the session. */
export function whenSignedOut(run: () => void) {
  onSignedOut = run;
}

export const api = createClient<paths>({ baseUrl: "/api/v1" });

api.use({
  onRequest({ request }) {
    if (request.method !== "GET" && request.method !== "HEAD") request.headers.set("X-CSRF-Token", csrf);
    return request;
  },
});

type Answer<T> = { data?: T; error?: unknown; response: Response };

/** Unwraps an answer, and turns every failure into an ApiError with a message for people. */
export async function call<T>(request: Promise<Answer<T>>): Promise<T> {
  let answer: Answer<T>;
  try {
    answer = await request;
  } catch {
    throw new ApiError("network", "The console cannot reach the control plane. Check your connection and try again.");
  }
  const { response } = answer;
  if (response.ok) return answer.data as T;
  const body = answer.error as Partial<ErrorBody> | undefined;
  const retry = Number(response.headers.get("Retry-After"));
  if (!body?.code && response.status === 413) throw new ApiError("too_large", "A web server in front of the console refuses files of this size. Raise its limit for uploads.", 413);
  const error = new ApiError(body?.code ?? "internal", body?.message ?? `The control plane answered with an error (${response.status}).`, response.status, retry || null);
  if ((error.code === "unauthenticated" || error.code === "mfa_required") && !new URL(response.url).pathname.includes("/auth/")) onSignedOut();
  throw error;
}

export const messageOf = (error: unknown): string | null =>
  !error ? null : error instanceof Error ? error.message : "Something went wrong.";

export const codeOf = (error: unknown): ErrorCode | null => (error instanceof ApiError ? error.code : null);
