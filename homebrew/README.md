# Homebrew tap

The cask of `neomcps` lives in [Neomcps-Devs/homebrew-tap](https://github.com/Neomcps-Devs/homebrew-tap), which
Homebrew calls `neomcps-devs/tap`. This folder documents how releases write it and holds no cask.

```sh
brew install neomcps-devs/tap/neomcps
brew upgrade neomcps
brew uninstall --zap neomcps      # also removes ~/.config/neomcps
```

## How a release writes it

- A `vX.Y.Z` tag runs `.github/workflows/release.yml`, which runs GoReleaser from `cli/` (`goreleaser release
  --clean`). Its `homebrew_casks` section (`cli/.goreleaser.yaml`), GoReleaser's current Homebrew publisher, renders
  `Casks/neomcps.rb` from the release's archives and checksums and pushes it to the tap's `main` branch with the
  message `neomcps vX.Y.Z`. The older `brews` section (formulas) is deprecated since GoReleaser v2.10 and is not used.
- The push uses the repository secret `HOMEBREW_TAP_GITHUB_TOKEN`: a fine-grained token with Contents read and write
  on `Neomcps-Devs/homebrew-tap` only. The release itself uses the workflow's own `GITHUB_TOKEN`.
- The cask installs the `neomcps` binary on macOS and Linux (amd64 and arm64), with homepage https://neomcps.com and
  the description "Command line for neo: sign in, manage domains and builds.". The binary is not notarized, so a
  post-install step removes macOS's quarantine attribute from it; without that, Gatekeeper refuses to run it. Its
  `zap` stanza removes the CLI's configuration directory; tokens in the system keychain are removed by
  `neomcps logout --all` first.

The same release's binaries are also published on npm as `@neomcps/cli` (`npm/README.md`), which works on Windows
too and is where tools that look for a product's CLI find it: they search npm and homebrew-core, not taps.

## Checking a change

```sh
cd cli
goreleaser check
goreleaser release --snapshot --clean   # writes the cask to cli/dist/homebrew/Casks/neomcps.rb, publishes nothing
```

Homebrew loads casks only from a tap, so to load the snapshot's cask, copy it into a scratch tap
(`brew tap-new --no-git <user>/scratch`, then `Casks/` under `brew --repository <user>/scratch`), run
`brew info --cask <user>/scratch/neomcps`, and `brew untap <user>/scratch` afterwards.
