# CFPanel Development

- Reply in Simplified Chinese unless requested otherwise.
- Read local docs/README.md and its linked plans before implementation.
- The user has resumed implementation: follow docs/README.md and track verified progress in docs/implementation-status.md. The full P1-P7 objective is not complete.
- Do not commit, push, tag or publish without explicit user authorization.
- The user authorized timely commits/pushes of verified progress and a tag-triggered workflow that builds and publishes multi-platform Releases. This does not authorize creating/pushing a release tag or publishing a Release from this session.
- Do not start a goal unless the user explicitly requests one.
- Default listen port is 19119. Do not silently select another port.
- Runtime data defaults to the startup working directory's .cfpanel.
- Never track docs/ or .ai-memory/, even with git add -f.
- Keep plans, runtime state, credentials and logs out of release assets.
- Keep dashboard authentication separate from Cloudflare authorization.
- Keep runtime start/stop separate from automatic startup policy.
- Reference projects and their local paths are recorded in the ignored development docs; do not modify either reference project.
- Keep public project descriptions independent; use the frontend visual reference recorded in docs, not another project's name.
- Preserve upstream MIT copyright and license notices when adapting source.
- Use apply_patch for manual edits and report actual verification coverage.
