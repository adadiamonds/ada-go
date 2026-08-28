# Publishing ada-go

Go modules have no registry to upload to: a module is published the moment a
public git repository with a `go.mod` at its root carries a semver tag. The
module path is `github.com/adadiamonds/adadiamonds-go`, so the public repository must
live at exactly that address. It is a snapshot mirror of this folder, in the
same way `adadiamonds/agent-tools` mirrors `packages/ada-agent-tools`.

## One-time setup (Cesar)

1. Create the PUBLIC repository `adadiamonds/adadiamonds-go` on GitHub (empty, no
   README; the first sync fills it). Description: "Official Go client for the
   Ada Diamonds API". Website: https://www.adadiamonds.com/developers.
2. Add the repository to the `AGENT_TOOLS_SYNC_TOKEN` fine-grained token's
   scope (contents: read and write), or create a matching secret
   `ADA_GO_SYNC_TOKEN` for CI.

## Release

Run from the monorepo root, on `main`, after the change has merged:

```bash
# 1. Bump Version in packages/ada-go/ada.go (also updates the User-Agent).
# 2. Test.
(cd packages/ada-go && go vet ./... && go test ./...)
# 3. Push the snapshot to the public repository.
bun run sync:ada-go
# 4. Tag the release in the public repository (the version from ada.go, with a v prefix).
ADA_GO_TAG=v0.1.0 bun run sync:ada-go
```

`sync-ada-go.sh` pushes `main` and, when `ADA_GO_TAG` is set, creates and
pushes that annotated tag. The Go module proxy and pkg.go.dev index a version
the first time anyone fetches it; warm them right away so the package page
exists before agents look for it:

```bash
curl -s https://proxy.golang.org/github.com/adadiamonds/adadiamonds-go/@v/v0.1.0.info
curl -s https://sum.golang.org/lookup/github.com/adadiamonds/adadiamonds-go@v0.1.0
open https://pkg.go.dev/github.com/adadiamonds/adadiamonds-go
```

pkg.go.dev shows the README, the license, and the repository link; the README
links back to https://www.adadiamonds.com/developers, which is how discovery
scanners confirm the module is the official SDK.

## After the first release

- Flip the "Publishing pending" wording in `apps/website/app/developers/sections/GoSdk.tsx`
  and `lib/agent/agent-mode.ts` (`sdk.go`) to the pkg.go.dev URL.
- Mention the module in `packages/ada-agent-tools/skills/ada-diamonds-api/SKILL.md`
  and re-run `bun run sync:agent-tools`.
