---
name: release
description: >-
  Releases a new version of sipgo-indoor-station (both the Go Home Assistant app
  and the HACS custom integration) with synchronized version bumps, changelogs,
  full Go/HA verification, git tag, and GitHub release notes. Use when the user
  asks to cut a release, bump and release a version, or prepare a changelog for
  a new version.
---

# Release `sipgo-indoor-station`

This repository ships both the **Home Assistant app** (`sipgo_indoor_station/`) and the **HACS custom integration** (`custom_components/sipgo_indoor_station/`) from one repo and shares a single version number (`X.Y.Z`, git tag `vX.Y.Z`).

## Steps

### 1. Inspect current state & changes since the last release

```bash
git status --short
git tag --sort=-v:refname | head -n 5
git log --oneline $(git describe --tags --abbrev=0 2>/dev/null || echo "")..HEAD
```

*(If no tags exist yet, run `git log --oneline`.)*

If the working tree has uncommitted changes, confirm with the user whether to include them in the release before proceeding.

### 2. Determine the new version

- Use the version requested by the user, or propose a semver bump (`patch` for fixes/polish, `minor` for new features/options, `major` for breaking changes).
- Verify it is greater than the current version in `sipgo_indoor_station/config.yaml`.

### 3. Bump all 4 version locations

Update the version string identically in all four files:

1. `pyproject.toml` — `version = "X.Y.Z"`
2. `sipgo_indoor_station/config.yaml` — `version: X.Y.Z`
3. `sipgo_indoor_station/internal/config/config.go` — `Version = "X.Y.Z"`
4. `custom_components/sipgo_indoor_station/manifest.json` — `"version": "X.Y.Z"`

Check no stale version reference was missed (ignore `go.mod`, `go.sum`, `uv.lock`):

```bash
grep -rnE '"0\.|version[:=]' pyproject.toml sipgo_indoor_station/config.yaml sipgo_indoor_station/internal/config/config.go custom_components/sipgo_indoor_station/manifest.json
```

### 4. Update both changelogs

Use concise [Keep a Changelog](https://keepachangelog.com/) sections (`Added`, `Changed`, `Fixed`, `Removed`) with the newest version at the top and today's ISO date (`YYYY-MM-DD`). Create either file with a `# Changelog` header if it does not exist yet.

1. **`sipgo_indoor_station/CHANGELOG.md`** — displayed in the Home Assistant app's **Changelog** tab. Include **app-relevant** changes only (SIP, WebRTC, config options, container image, discovery).
2. **`CHANGELOG.md`** (repo root) — full release notes covering both **App** and **Integration** (plus any breaking/upgrade notes). This text becomes the GitHub Release body shown in HACS.

Example entry format for `CHANGELOG.md`:

```markdown
## [0.1.2] - 2027-01-01

### App
- Added ...

### Integration
- Changed ...
- Fixed ...
```

And for `sipgo_indoor_station/CHANGELOG.md`:

```markdown
## [0.1.2] - 2027-01-01

### Added
- ...

### Fixed
- ...
```

If a release only touches one component, note `No app changes.` or `No integration changes.` rather than omitting the section.

### 5. Run full verification

```bash
cd sipgo_indoor_station && go vet ./... && go test -race ./... && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o sipgo-indoor-station ./cmd/sipgo-indoor-station
cd .. && uv run --group test pytest -v tests/test_ha_e2e.py
python3 -c "import json, yaml, pathlib; yaml.safe_load(pathlib.Path('sipgo_indoor_station/config.yaml').read_text()); [json.loads(p.read_text()) for p in pathlib.Path('custom_components').rglob('*.json')]; print('CONFIG/JSON OK')"
```

Confirm all checks pass before committing. Do not commit the compiled `sipgo_indoor_station/sipgo-indoor-station` binary (it is gitignored).

### 6. Commit, tag, and verify

```bash
git add pyproject.toml uv.lock sipgo_indoor_station/config.yaml sipgo_indoor_station/internal/config/config.go custom_components/sipgo_indoor_station/manifest.json CHANGELOG.md sipgo_indoor_station/CHANGELOG.md
git commit -m "Release vX.Y.Z"
git tag -a vX.Y.Z -m "Release vX.Y.Z"
```

*(Include any previously approved uncommitted changes in the commit if releasing them together; skip `uv.lock` if unchanged.)*

### 7. Push & publish (confirm with user first)

Wait for explicit confirmation from the user before pushing or creating the GitHub Release:

```bash
git push origin main vX.Y.Z
gh release create vX.Y.Z --title "vX.Y.Z" --notes "<matching CHANGELOG.md section>"
```

After pushing:
- `.github/workflows/publish-image.yml` builds and pushes `ghcr.io/<owner>/sipgo-indoor-station-{amd64,aarch64}:X.Y.Z` and `:latest`.
- `.github/workflows/ci.yml` runs Go tests, Docker build, `hassfest`, `hacs/action`, and HA Core E2E tests.
- HACS detects the new GitHub Release, and Home Assistant Supervisor detects the bumped `version:` in `sipgo_indoor_station/config.yaml` once the container image finishes publishing.
