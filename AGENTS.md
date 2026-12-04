# CFPanel Development

- Reply in Simplified Chinese unless requested otherwise.
- Read local docs/README.md and its linked plans before implementation.
- The user has resumed implementation: follow docs/README.md and track verified progress in docs/implementation-status.md. The full P1-P7 objective is not complete.
- Do not commit, push, tag or publish without explicit user authorization.
- The user has authorized making cfpanel public and timely commits/pushes of verified development progress. Tags and Releases still need explicit authorization.
- Do not start a goal unless the user explicitly requests one.
- Default listen port is 19119. Do not silently select another port.
- Runtime data defaults to the startup working directory's .cfpanel.
- Never track docs/ or .ai-memory/, even with git add -f.
- Keep plans, runtime state, credentials and logs out of release assets.
- Keep dashboard authentication separate from Cloudflare authorization.
- Keep runtime start/stop separate from automatic startup policy.
- Reference EdgePick and linux-scripts/cf.sh without modifying either repo.
- Reference locations are $HOME/edgepick and $HOME/linux-scripts/cf.sh; record these paths in the ignored development docs.
- Preserve license notices when adapting EdgePick source.
- Use apply_patch for manual edits and report actual verification coverage.
