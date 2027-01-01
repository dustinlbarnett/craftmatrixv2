# CraftMatrix web console

The browser interface of CraftMatrix (module M7). It is a React app that only talks to the API in
`contracts/api.openapi.yaml`, and it runs in full against the mock API.

## Run it

```sh
go run ./cmd/mock-api          # in the repository root, serves on port 8080
cd web && npm ci && npm run dev
```

Sign in as `admin`, `operator` or `viewer` with the password `mock-password` and the code `000000`.
Set `CRAFTMATRIX_API` to use a real control plane instead, such as `CRAFTMATRIX_API=http://127.0.0.1:9000`.

| Command | What it does |
| --- | --- |
| `npm run build` | Type checks and writes the static files to `dist/` |
| `npm run lint` | ESLint and Stylelint, including the theme rules below |
| `npm test` | Unit tests of the logic |
| `npm run e2e` | Every flow in a browser, in both themes. Needs Go and `npx playwright install chromium` |
| `npm run generate` | Writes `src/api/schema.d.ts` again after the API contract changed |
| `npm run generate:check` | Fails if that file is out of date |

## What it needs from the control plane

- The files in `dist/` served at `/`, with `index.html` for every path that is not a file, `/api` or an API error.
  Files in `dist/assets/` have a hash in their name and can be cached forever. `index.html` should not be cached.
- The API at `/api/v1` on the same origin, because the session is a `SameSite=Strict` cookie. Each change sends the
  session's token in `X-CSRF-Token`.
- `GET /api/v1/events` and `/api/v1/log-sets/{id}/stream` without buffering, as server-sent events.
- Uploads in pieces of 32 MB, so a reverse proxy in front must allow requests of that size. Imports and server packs use tus 1.0.0,
  and `src/api/upload.ts` sends all other files. Both go on while the person looks at other pages (`src/lib/transfers.ts`).

- `sw.js` and `manifest.webmanifest` from `public/` at `/`, also not cached, and HTTPS with a certificate that the browser trusts.
  Without that the console works, but cannot be installed as an app.

It loads nothing from other sites, not even pictures of plugins, so a content security policy of `default-src 'self'` works if styles also allow
`'unsafe-inline'`, which the scroll lock behind open dialogs needs.

## Layout

| Directory | What is in it |
| --- | --- |
| `src/theme/` | Themes, which are lists of CSS variables, and the page reset |
| `src/components/` | All shared components. Only these have styles |
| `src/features/` | The screens, by subject. They combine components and never set a style |
| `src/app/` | Routes, navigation and the role that each screen needs (`screens.tsx`) |
| `src/api/` | The typed client, every read (`queries.ts`), changes (`useAction`) and live updates (`live.ts`) |
| `src/lib/` | Small functions without React, such as formats and cron |
| `e2e/` | Browser tests. Each test gets its own mock API |

What the console calls states, jobs and steps is in `src/features/words.ts`.

## Installed as an app

Browsers can install the console, because it has a manifest, icons and a service worker in `public/`. The service worker
only shows `offline.html` when the control plane does not answer. It stores no screens and no data, so an installed
console is always the version of the control plane. It runs in builds only, not in `npm run dev`.

The service worker also shows the alerts that the control plane pushes. `src/app/push.ts` turns them on for a browser.

On a phone or tablet, `InstallNotice` offers the app above every screen. It has an **Install** button where the browser
allows that, which is Chrome and its relatives on Android, and names the steps everywhere else. **Not now** hides it for good in that
browser, and so does installing.

The PNG icons are drawn from `icon.svg`. The maskable one and Apple's have no round corners and more space around the
mark, because the device cuts them to its own shape.

## Light and dark mode, and color themes

The switch at the bottom of the navigation picks light mode, dark mode or that of the device, which is the default. The
choice is saved in the browser, not in the account. `public/look.js` applies it before the page is first drawn.

**Your account** has the color themes, which are named after Minecraft biomes and are in `src/theme/biomes.css`. Each has
colors for both modes, and is saved in the same way.

## Change the look

A theme is one CSS file such as `src/theme/default.css`. To add one:

1. Copy `src/theme/default.css`, change the selector to `[data-theme="name"]` and change the values. What you leave out stays as in the default.
2. Import it and add it to `themes` in `src/theme/index.ts`. People can then pick it.
3. Build with `VITE_THEME=name` to make it the theme of everyone who has not picked one, or open the console with `?theme=name` to try it.

Components take props that say what something is for (`kind="danger"`, `tone="warn"`), not how it looks. The build
enforces the split: `npm run lint` fails if a screen uses an HTML element, a class, a style or an icon directly, or if a
stylesheet outside a theme has a fixed color, font or space. `src/theme/test.css` is a second look that is different on
purpose, and all browser tests run on it too.

## Tests

Browser tests find things by role and label, as a person or a screen reader would, and never by CSS class. They also
check every screen for WCAG 2.1 AA problems in light and dark mode, and for overflow on a phone.
