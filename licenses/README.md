# Notices of other people's software

CraftMatrix passes on open source software in its images, in the agent and in the console. The licenses ask for their text and copyright lines to go with it, and MPL-2.0 and GPL-2.0 also for a way to the source code.

CraftMatrix itself is under [AGPL-3.0](../LICENSE), so what goes into its programs must allow that. MIT, BSD, ISC, 0BSD, Apache-2.0 and MPL-2.0 do. GPL-2.0-only does not, and is fine only for separate programs in the same image, such as BusyBox.

| File | What it is about | How it stays right |
| --- | --- | --- |
| `go.txt` | The Go modules inside the API and the agent | `go test ./licenses` fails if it is out of date. Add `-update` to write it again |
| `images.txt` | What the base images `alpine` and `caddy` bring along | By hand, when the base images in `deploy/Dockerfile` change. It has Caddy and OpenSSL, and what is only under the GPL |

The packages inside the console are not in a file, because `web/licenses.ts` collects them from each build.

People find the notices here:

- `/licenses.html`, which the page **About CraftMatrix** links to, has all of them. It is in the image `craftmatrix-caddy`.
- The image `craftmatrix-api` has the license of CraftMatrix and both files in `/usr/share/licenses/craftmatrix/`.
- `craftmatrix-agent licenses` shows the license of CraftMatrix and `go.txt`, because the agent also goes to each host by itself.

Both the test and the console's build fail when a dependency has no license text. The test also fails for a kind of license that it does not know. Read what a new kind asks for before you add it.

In both files, a line of 80 `=` stands between notices. Each notice has the license's [SPDX name](https://spdx.org/licenses/), a line for each component that ends with its address, an empty line and the text.
