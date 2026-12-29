## Working in this repo

- Check: `go vet ./... && go test ./...`
- Deploy: `task --dry` first, then `task` or one target (`task --list`). Manual only; run it when the user asks. Secrets and addresses come from the root `.env` (template `.env.example`); see `docs/setup.md`.
- Stacks live in the [deploys](https://github.com/nikbogman/deploys) repo and deploy on a push to its `main`: each machine's program pulls its own folder (`compute/`, `hub/`). `./up.sh <machine>/<stack>` there is the manual override. Their secrets are sops-encrypted `secrets.env` files.
- hub and compute update themselves from GitHub releases: tag `vX.Y.Z` on `main` and push the tag to ship one. A `task` deploy from anything but a clean release tag pins that binary.
- New Go service: `cmd/<name>/` + `internal/<name>/`, plus a task in `Taskfile.yml` that calls `_service`.

## Domain docs

- Vocabulary: `CONTEXT.md` (single context). Name domain concepts by its terms, never the synonyms it lists under _Avoid_. A missing term is either invented language or a real gap; raise gaps for `/domain-modeling`.
- Decisions: `DESIGN.md#design-decisions`, one bullet each with its reason. Record new ones there, not in `docs/adr/`. When your output contradicts one, say so explicitly.
