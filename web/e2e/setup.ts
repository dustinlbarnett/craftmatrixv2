import { execFileSync } from "node:child_process";
import { fileURLToPath } from "node:url";

export const mockBinary = fileURLToPath(new URL("../node_modules/.cache/mock-api", import.meta.url));

/** Builds the mock API once. Each worker then runs its own copy. */
export default function setup() {
  execFileSync("go", ["build", "-o", mockBinary, "./cmd/mock-api"], { cwd: fileURLToPath(new URL("../..", import.meta.url)), stdio: "inherit" });
}
