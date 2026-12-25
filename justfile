# Strata engine repository tasks (docs/spec/01-architecture.md §11).
set shell := ["bash", "-euo", "pipefail", "-c"]

gobin := `go env GOPATH` + "/bin"
export PATH := gobin + ":" + env_var("PATH")
pkg := "github.com/zbmowrey/strata/engine/internal/version"
version := `git describe --tags --match 'v*' --abbrev=0 2>/dev/null | sed 's/^v//' || true`
commit := `git rev-parse HEAD 2>/dev/null || true`
ldflags := "-s -w -X " + pkg + ".Version=" + (if version == "" { "0.1.0-dev" } else { version }) + " -X " + pkg + ".Commit=" + commit

default:
    @just --list

# Build ./bin/strata.
build:
    cd engine && CGO_ENABLED=0 go build -trimpath -ldflags "{{ldflags}}" -o ../bin/strata ./cmd/strata

# Build and install strata into $(go env GOPATH)/bin (or $PREFIX/bin).
install: build
    #!/usr/bin/env bash
    set -euo pipefail
    dest="${PREFIX:+$PREFIX/bin}"; dest="${dest:-{{gobin}}}"
    mkdir -p "$dest" && install -m 0755 bin/strata "$dest/strata" && echo "$dest/strata"

# Unit, integration and race tests with the per-package coverage floor.
test:
    cd engine && go test -race -shuffle=on -coverprofile=../coverage.out -covermode=atomic ./...
    cd engine && go run ./tools/covercheck -min 80 ../coverage.out

# Every gate, identical to CI.
check: fmt-check tidy-check lint vuln sast secrets typos shell plugin-lint strata-lint

# Gates over staged changes (git pre-commit hook).
check-staged: fmt-check lint typos shell
    gitleaks protect --staged --no-banner --redact --config .gitleaks.toml

fmt-check:
    #!/usr/bin/env bash
    set -euo pipefail
    out="$(cd engine && gofumpt -l . && goimports -local github.com/zbmowrey/strata -l .)"
    if [ -n "$out" ]; then echo "not formatted (run: just fmt):"; echo "$out"; exit 1; fi

# go.mod and go.sum hold exactly what the code imports.
tidy-check:
    cd engine && go mod tidy -diff

lint:
    cd engine && golangci-lint run --config ../.golangci.yml ./...

vuln:
    cd engine && govulncheck ./...

sast:
    #!/usr/bin/env bash
    set -euo pipefail
    dirs=(); for d in engine plugin scripts; do [ -d "$d" ] && dirs+=("$d"); done
    semgrep scan --quiet --error --metrics=off --jobs 2 --config .semgrep/ --config p/golang --config p/typescript --config p/secrets "${dirs[@]}"

secrets:
    gitleaks detect --no-banner --redact --config .gitleaks.toml --source .

typos:
    typos

shell:
    #!/usr/bin/env bash
    set -euo pipefail
    files="$(git ls-files '*.sh' '*.bash')"
    if [ -z "$files" ]; then exit 0; fi
    shellcheck $files && shfmt -d -i 2 $files

plugin-lint:
    #!/usr/bin/env bash
    set -euo pipefail
    if [ -f plugin/package.json ]; then cd plugin && pnpm install --frozen-lockfile --silent && pnpm run lint; fi

strata-lint:
    #!/usr/bin/env bash
    set -euo pipefail
    if [ -f .strata/config.toml ]; then just build >/dev/null && ./bin/strata lint; fi

# Apply all formatters.
fmt:
    cd engine && gofumpt -w . && goimports -local github.com/zbmowrey/strata -w .
    if [ -f plugin/package.json ]; then cd plugin && pnpm run fmt; fi

# Performance benchmarks vs. baseline, plus the retrieval bench.
bench:
    cd engine && go test -run '^$' -bench . -benchtime 1x ./... >/dev/null
    just build >/dev/null && ./bin/strata bench perf --budgets "${STRATA_BUDGETS:-strict}"

plugin-check:
    claude plugin validate plugin/
    cd plugin && pnpm install --frozen-lockfile --silent && pnpm run lint
    claude plugin test plugin/

# Run strata doctor against this repository.
doctor: build
    ./bin/strata doctor

# Install the git pre-commit hook (runs `just check-staged`).
hooks:
    printf '#!/bin/sh\nexec just check-staged\n' > .git/hooks/pre-commit && chmod +x .git/hooks/pre-commit && echo .git/hooks/pre-commit

# Tag a release (asks nothing — run only with the owner's go-ahead).
# Tags vX.Y.Z (release + plugin) and engine/vX.Y.Z (Go module in engine/) and pushes them;
# .github/workflows/release.yml then builds, signs and attests into a DRAFT GitHub release.
# Run on main after merging.
release VERSION:
    #!/usr/bin/env bash
    set -euo pipefail
    v="{{VERSION}}"
    [[ "$v" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "release: VERSION must look like v0.1.0" >&2; exit 4; }
    [[ "$(git rev-parse --abbrev-ref HEAD)" == "main" ]] || { echo "release: run on main" >&2; exit 4; }
    git diff --quiet && git diff --cached --quiet || { echo "release: working tree not clean" >&2; exit 1; }
    pv="v$(python3 -c 'import json;print(json.load(open("plugin/.claude-plugin/plugin.json"))["version"])')"
    [[ "$pv" == "$v" ]] || { echo "release: plugin.json version $pv != $v" >&2; exit 1; }
    grep -q "^## \[${v#v}\]" CHANGELOG.md || { echo "release: CHANGELOG.md has no [${v#v}] section" >&2; exit 1; }
    git tag -a "$v" -m "Strata $v"
    git tag -a "engine/$v" -m "Strata engine $v (Go module)"
    git push origin "$v" "engine/$v"
    echo "release: tags pushed; watch the build with: gh run watch \$(gh run list --workflow release.yml --limit 1 --json databaseId --jq '.[0].databaseId')"

# Local release dry run: cross-compiled archives in dist/, nothing published.
release-snapshot:
    GORELEASER_CURRENT_TAG="$(git describe --tags --abbrev=0 --match 'v*')" goreleaser release --snapshot --clean --skip=before,publish,sign

# `--admin` bypasses only the main-review ruleset (reviews, code owners); main-baseline (CI,
# up-to-date branch, linear history) has no bypass. Run only with the owner's go-ahead.
# Merge a PR as the owner: update the branch, wait for required checks, squash-merge.
merge PR:
    #!/usr/bin/env bash
    set -euo pipefail
    before="$(gh pr view {{PR}} --json headRefOid --jq .headRefOid)"
    gh pr update-branch {{PR}} --rebase >/dev/null 2>&1 || true
    after="$(gh pr view {{PR}} --json headRefOid --jq .headRefOid)"
    if [[ "$before" != "$after" ]]; then echo "merge: rebased onto main; waiting for checks to start"; sleep 20; fi
    gh pr checks {{PR}} --required --watch --fail-fast --interval 30
    gh pr merge {{PR}} --squash --admin
