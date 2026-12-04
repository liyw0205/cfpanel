# Third-Party Notices

CFPanel adapts the store, administrator authentication, local service client,
Vue feedback/dialog components and embedded frontend pattern from
[EdgePick](https://github.com/liyw0205/edgepick), copyright 2026 EdgePick
contributors, MIT licensed. Its copyright and license are preserved in LICENSE.
Cloudflare Tunnel operations are independently implemented against the official
cloudflared CLI; linux-scripts/cf.sh is a behavioral reference, not copied code.

Runtime/build dependencies are pinned in go.mod/go.sum and web/package-lock.json.
They retain their upstream licenses: Go and golang.org/x packages (BSD-3-Clause),
gofrs/flock (BSD-3-Clause), Vue, Vite and vue-tsc (MIT), TypeScript
(Apache-2.0), and @lucide/vue (ISC).
cloudflared is downloaded only on explicit request and remains a separate
Cloudflare binary, licensed by its own upstream (Apache-2.0).
