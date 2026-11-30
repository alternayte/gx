# Gx build gate.
set shell := ["bash", "-euo", "pipefail", "-c"]

# The gate. Run this before every commit.
verify: build vet runtime test checks e2e parity fallback

# The same gate under the global agent-instruction name.
check: verify

# Build the browser runtime from its TypeScript source.
runtime:
    bun build runtime/js/gx.ts --outfile runtime/js/gx.js --target browser --minify
    bun build runtime/js/behavior.ts --outfile runtime/js/behavior.js --target browser --minify
    bun build runtime/js/tabs.ts --outfile runtime/js/tabs.js --target browser --minify
    bun build runtime/js/toast.ts --outfile runtime/js/toast.js --target browser --minify
    bun build runtime/js/overlay.ts --outfile runtime/js/overlay.js --target browser --minify
    bun build runtime/js/theme.ts --outfile runtime/js/theme.js --target browser --minify
    bun build runtime/js/island.ts --outfile runtime/js/island.js --target browser --minify
    bun build runtime/js/tool.ts --outfile runtime/js/tool.js --target browser --minify
    bun build runtime/js/nav.ts --outfile runtime/js/nav.js --target browser --minify
    bun build runtime/js/topic.ts --outfile runtime/js/topic.js --target browser --minify
    bun build runtime/js/forms.ts --outfile runtime/js/forms.js --target browser --minify
    bun build runtime/js/dev.ts --outfile internal/devserver/devclient.js --target browser --minify
    bun build runtime/js/widget.ts --outfile runtime/js/widget.js --target browser --minify
    bun build runtime/js/widget-behaviors.ts --outfile runtime/js/widget-behaviors.js --target browser --minify
    bun build runtime/js/widget-element.ts --outfile internal/widgetelement/element.js --target browser --minify

# Drive the real app in a real browser. The repo's own gate only (G3).
# With no arguments it runs every spec file; see tests/e2e/run.sh for the
# arguments that the CI shards give.
e2e *specs:
    cd tests/e2e && bun install --frozen-lockfile
    bash tests/e2e/run.sh {{specs}}

# Visual parity against the dev-only shadcn reference (REQ-REG-08).
parity:
    cd tools/shadcn-ref && bun install --frozen-lockfile
    go run ./internal/refcss -in tools/shadcn-ref/src/theme.css -out tools/shadcn-ref/public/ref.css
    cd tests/e2e && bun install --frozen-lockfile
    bash tests/e2e/record.sh ./parity.browsers.ts

# The example shop renders the same bytes with compiled templates and with
# interpreted templates (REQ-DEV-05).
parity-render:
    go test -count=1 ./internal/interp ./internal/parityrender

build:
    rm -rf .gx-build; mkdir -p .gx-build; trap 'rm -rf .gx-build' EXIT; go build -o .gx-build ./...

vet:
    go vet ./...

# The time budgets (NFR-02, NFR-06, NFR-11, REQ-DEV-11) are timings on a quiet
# machine, so their packages run one at a time with nothing else beside them.
# The MCP tools start Chrome under deadlines, so their package is in this group.
# -p 1 also builds one test binary at a time, so a run with no tests builds
# them all in parallel first. The CI recipes give -count=1: then go test does
# not hash every file that a test opened to cache the result, which takes
# about a minute per package on windows.
timed := "./internal/devserver ./internal/lsp ./internal/exporter ./internal/mcpserver"
timed_re := "/internal/(devserver|lsp|exporter|mcpserver)$"

# The packages that build and start many apps.
apps_re := "/internal/(fuzz|docscheck|docsgen)$|/internal/editors/highlight$|/tests/review/"

# Every Go test. The timed packages run first; the full run then takes their
# results from the cache. internal/build/slowtests writes the output of the
# failed tests and lists the 25 slowest tests; it fails when a test fails.
# CI runs the same tests in four jobs: test-timed, test-gxcli, test-apps and
# test-rest.
test:
    go test -run '^$' {{timed}}
    { go test -json -timeout 40m -p 1 {{timed}} && go test -json -timeout 40m ./... && (cd docs && go test -json -timeout 40m ./...); } | go run ./internal/build/slowtests -n 25

# The timed packages, one at a time.
test-timed:
    go test -run '^$' {{timed}}
    go test -json -count=1 -timeout 40m -p 1 {{timed}} | go run ./internal/build/slowtests -n 25

# The tests of gxcli. They change the state of the process (the environment,
# os.Stdout, the plugin directives), so most of them run one at a time.
test-gxcli:
    go test -json -timeout 40m ./gxcli | go run ./internal/build/slowtests -n 25

# The packages that build and start many apps.
test-apps:
    go test -json -timeout 40m $(go list ./... | grep -E '{{apps_re}}') | go run ./internal/build/slowtests -n 25

# Every other Go test, and the docs module.
test-rest:
    { go test -json -timeout 40m $(go list ./... | grep -v -E '{{timed_re}}|/gxcli$|{{apps_re}}') && (cd docs && go test -json -timeout 40m ./...); } | go run ./internal/build/slowtests -n 25

# The fast packages, for the platform jobs of CI. The packages left out build
# many apps or start Chrome; the gate runs them. CI runs the two halves on
# windows in two jobs.
test-fast: test-fast-timed test-fast-rest

# The timed packages of test-fast, one at a time.
test-fast-timed:
    go test -run '^$' ./internal/devserver ./internal/lsp ./internal/exporter
    go test -count=1 -timeout 40m -p 1 ./internal/devserver ./internal/lsp ./internal/exporter

# The rest of test-fast.
test-fast-rest:
    go test -timeout 40m $(go list ./... | grep -v -E '/gxcli$|/internal/(compiler|docscheck|fuzz|mcpserver|devserver|lsp|exporter)$|/internal/editors/highlight$|/tests/review/')

# Write the component pages of the docs site from registry/, then the
# generated Go and the stylesheet of the docs app (REQ-DOC-02).
docs-gen:
    go run ./internal/docsgen
    tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT; go run ./cmd/gx build -main . -o "$tmp/docs" docs

# Rebuild the published files of the official registry: index.json and
# items/. `gx add` reads them when the registry directory is the source.
registry:
    tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT; go run ./cmd/gx registry build --out "$tmp" registry && cp "$tmp/index.json" registry/index.json && rm -rf registry/items && cp -R "$tmp/items" registry/items

# gx fuzz on a new app that copies each item of the registry with gx add
# (issue 27). It needs Chrome. The seed is fixed, so a run repeats; give
# another seed to look further: just registry-fuzz 42.
registry-fuzz seed="1":
    tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT; \
    go build -o "$tmp/gx" ./cmd/gx; \
    "$tmp/gx" init --adapter datastar --module example.com/demo --replace "$PWD" --registry "$PWD/registry" "$tmp/demo" > /dev/null; \
    for item in registry/items/*.json; do "$tmp/gx" add "$(basename "$item" .json)" "$tmp/demo" > /dev/null; done; \
    GOFLAGS=-mod=mod "$tmp/gx" fuzz --seed {{seed}} --app "$tmp/demo"

# Capture the result pages that the guides show, from the sample apps of the
# guides. TestREQ_DOC_04_Samples fails when a capture is stale.
docs-results:
    rm -rf docs/site/results && mkdir -p docs/site/results
    GX_DOCS_RESULTS=write go test -count=1 -timeout 40m ./internal/docscheck -run TestREQ_DOC_04_Samples

# Run the docs site with rebuild and reload.
docs-dev:
    cd docs && go run ../cmd/gx dev -main .

# Export the docs site to docs/dist.
docs-export:
    go run ./cmd/gx export -main . --out docs/dist docs

checks:
    for f in checks/*.sh; do if [ -x "$f" ]; then "$f"; fi; done

trace:
    "checks/trace.sh"

forbid:
    "checks/forbid.sh"

bench-render:
    "scripts/bench-render.sh"

bench-build:
    "scripts/bench-build.sh"

# The 100-page export budget (NFR-11).
bench-export:
    go test ./internal/exporter -run TestNFR_11 -v -count=1 -timeout 300s

bench-dev:
    go test ./internal/devserver -run "TestNFR_01|TestNFR_02" -count=1 -v

# The Deedbox docs parity checklist (REQ-CNT-14).
parity-docs:
    cd tests/e2e && bun test deedbox.spec.ts

# Visual parity of examples/deedbox-docs with the Starlight pages in
# tests/e2e/starlight-ref (F-92). scripts/starlight-ref.sh writes the pages.
parity-starlight:
    cd tests/e2e && bun install --frozen-lockfile
    bash tests/e2e/record.sh ./starlight.browsers.ts

# The LSP latency budgets (NFR-06).
bench-lsp:
    go test ./internal/lsp -run TestNFR_06 -v

# The VS Code extension smoke test (REQ-TLS-05). Needs node.
vscode-smoke:
    "scripts/vscode-smoke.sh"

# The headless Neovim smoke test (REQ-TLS-06). Needs nvim 0.11+.
nvim-smoke:
    "scripts/nvim-smoke.sh"

# The JetBrains plugin UI smoke test (REQ-TLS-07). Needs a JDK and a desktop
# session. GX_IDE_PATH names an installed IDE; without it Gradle downloads one.
jetbrains-smoke:
    "scripts/jetbrains-smoke.sh"

# The Delve breakpoint test (REQ-TLS-08). Needs dlv.
delve-smoke:
    "scripts/delve-smoke.sh"

# The real Tailwind download test (REQ-STY-01). Needs network.
tailwind-smoke:
    "scripts/tailwind-smoke.sh"

# Rebuild the class group table of gx.Cx from the pinned tailwind-merge
# (REQ-STY-04). Bun reads the tailwind-merge source in tools/shadcn-ref.
cx-table:
    cd tools/shadcn-ref && bun install --frozen-lockfile
    bun run tools/twmerge/gen.ts tools/shadcn-ref/node_modules/tailwind-merge/src cxtable.go
    gofmt -w cxtable.go

# Rebuild the test cases of gx.Cx from the test suite of the pinned
# tailwind-merge release (REQ-STY-04). Needs network: the tests are not in
# the npm package.
cx-cases:
    bash tools/twmerge/cases.sh

# Check the user docs against the rules of ASD-STE100 that a program can
# decide (NFR-10).
ste-lint:
    go run ./internal/stelint/cmd/stelint docs/content README.md

# Record the GIF of the dev loop for the README (REQ-DOC-05). Needs Chrome.
readme-gif:
    go run ./internal/build/devgif

evidence:
    go run ./internal/build/evidence --write

evidence-check:
    go run ./internal/build/evidence --check

# Registry accessibility: zero serious or critical axe violations (REQ-REG-09).
a11y:
    bash tests/e2e/record.sh a11y.spec.ts

# The fallback path of partly supported platform features (REQ-REG-13).
fallback:
    bash tests/e2e/record.sh ./fallback.browsers.ts
