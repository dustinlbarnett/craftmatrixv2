/* global document, localStorage */
// Sets the person's choice of light or dark mode and of a color theme before the page is
// first drawn, so that it does not flash in another one. src/theme/index.ts does the rest.
try {
  const { dataset } = document.documentElement;
  const mode = localStorage.getItem("craftmatrix.mode");
  const theme = localStorage.getItem("craftmatrix.theme");
  if (mode === "light" || mode === "dark") dataset.mode = mode;
  if (theme) dataset.theme = theme;
} catch {
  // Storage can be blocked. The page then has the default look and matches the device.
}
