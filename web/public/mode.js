/* global document, localStorage */
// Sets the person's choice of light or dark mode before the page is first drawn, so
// that it does not flash in the other one. src/theme/index.ts does everything else.
try {
  const mode = localStorage.getItem("craftmatrix.mode");
  if (mode === "light" || mode === "dark") document.documentElement.dataset.mode = mode;
} catch {
  // Storage can be blocked. The page then matches the device.
}
