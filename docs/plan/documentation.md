# Documentation and beginner-workflow implementation plan

## Objective

Make the ordinary `got` workflow as direct as the equivalent Git workflow, publish every project
document as local HTML, and make every current terminal example traceable to a real execution.
Retain the complete protocol, operations, security, and agent references without putting their
advanced flags in the beginner path.

This plan covers all seven items in `bugs.md`. Items 1–5 retain their original implementation plan;
item 6 adds topic-led information architecture and item 7 adds an original raven identity.

| `bugs.md` item | Tracking issue | Result |
| --- | --- | --- |
| 1. Complete pre-rendered local documentation | [#44](https://github.com/pijalu/got/issues/44) | Every project Markdown source has a local HTML page and checked links |
| 2. Simple defaults first | [#45](https://github.com/pijalu/got/issues/45) | Ordinary examples operate in the current repository without `--repo` or `--user` |
| 3. Git-like quickstart, identity, and clone | [#46](https://github.com/pijalu/got/issues/46) | Global Git identity works and clone infers a safe destination |
| 4. Commands visibly separated from output | [#47](https://github.com/pijalu/got/issues/47) | Named real executions generate consistently styled terminal examples |
| 5. Existing repositories and Git interoperability | [#48](https://github.com/pijalu/got/issues/48) | An existing Git checkout can adopt `got` and keep using Git |
| 6. Topic-led website organization | [#49](https://github.com/pijalu/got/issues/49) | Readers navigate by goals and audiences, not source filenames |
| 7. Raven icon | [#50](https://github.com/pijalu/got/issues/50) | The maintainer-supplied local raven SVG anchors the got documentation brand |

## Current evidence and constraints

- `cmd/gotdocs` and `internal/docsgen` already provide deterministic pre-rendering, a document
  catalogue, relative-link rewriting, fragment validation, and rejection of GitHub `/blob/`
  document-content links. `.github/workflows/pages.yml` already builds, validates, uploads, and
  deploys that artifact. Reuse these components; do not introduce a second site generator.
- The current local generation run rendered 18 documents and 20 HTML pages and checked 656 local
  links. The tracked root file `bugs.md` is nevertheless omitted: `docsgen.Sources` walks
  `docs/**/*.md` but uses a fixed list for root and skill documents. It also cannot automatically
  discover a future project Markdown file outside `docs/`.
- Local commands already default `--repo` to `.` and discover a repository upward from the working
  directory. The deficiency in the ordinary path is primarily the documentation and executable
  examples, which repeatedly pass `--repo` and `--user`.
- `internal/gitlocal/worktree.go` currently checks an explicit author, repository config, then
  `GIT_AUTHOR_NAME` / `GIT_AUTHOR_EMAIL`; it does not load global Git identity. Canonical Git gives
  author environment variables precedence over config and merges config values per key.
- `cloneLocation` currently requires a destination. Every valid locator can instead supply its
  canonical repository ID through `source.RepositoryOf`, without using a display name as a path.
- `scripts/documentation-quickstart.sh`, `docs/quickstart-transcript.md`, and
  `TestE2EDocumentationQuickstarts` already execute a real publisher/consumer workflow. The current
  E2E checks selected output strings, but manually copied excerpts are not tied to individual
  executions. The landing page also has hand-maintained `<pre>` examples.
- `docs/git.md` and `docs/seeding.md` contain interoperability material, but it is not a simple
  existing-repository path in the main quickstart.

Protocol v1, ML-DSA-87 authentication, Ed25519-only BEP-44 discovery, verification order, public
sharing, keyed writes, daemon auto-policy, discovery defaults, and remote-daemon security remain
unchanged. Explicit `--repo`, `--user`, locator, discovery, tracker, and daemon options remain
supported and documented in reference/advanced sections. Git stays optional for the `got`
quickstart; workflows that explicitly use canonical Git or `got push` state that requirement.

## 0. Characterize before changing behavior

Begin each implementation issue with a focused failing test and attach the actual RED result to
that issue. Do not replace the original reproduction with a test that merely passes after a rewrite.

1. Add a source-inventory fixture containing root, nested, skill, excluded research, and generated
   Markdown files. Assert that every project-owned source is rendered. Add a repository-level check
   that specifically catches the currently omitted `bugs.md` and rejects silent omissions when a
   project Markdown file is added.
2. Add identity tests with isolated `HOME`, XDG, global, local, and author-environment values. Run
   the same cases against canonical Git and the go-git engine. Include the no-Git-on-`PATH` route.
3. Add table-driven `cloneLocation` cases with an omitted, explicit, empty, and extra destination
   for repository-ID, packed, magnet, pointer, torrent, and `follow:` locators. The omitted cases
   must fail before the implementation for the intended reason.
4. Add a documentation test that resolves every named quickstart/landing terminal fragment to a
   recorded command, exit status, and output. Demonstrate failure with a stale command and with
   output attached to the wrong command.
5. Add an E2E beginning with `git init` and real Git commits, not a `got`-created fixture. Assert
   that `got init` preserves the existing repository and that a canonical Git consumer can fetch a
   later publication.

Keep the focused tests as permanent regression coverage after their respective fixes.

## 1. Render the complete project documentation locally — #44

### Implementation

1. Change `internal/docsgen/sources.go` to inventory project-owned `*.md` files recursively from the
   checkout root. Include root files such as `README.md`, `AGENTS.md`, and `bugs.md`, all of
   `docs/`, and `skills/`; retain `LICENSE` rendering.
2. Exclude only explicit non-project/generated trees: `.git/`, `research/` (vendored provenance),
   `bin/`, `dist/`, and other generated dependency/output directories if introduced. Do not exclude
   a Markdown file merely because it is outside `docs/`. Skip symlinks and reject unreadable or
   non-regular intended sources rather than following paths outside the checkout.
3. Reuse `documentOutput`, Goldmark rendering, the catalogue, navigation, and `Validate`. Ensure a
   newly discovered document appears in the catalogue and on every page's document index.
4. Keep project-document links local. Rewrite relative Markdown links and fragments to the generated
   `.html` target. Continue allowing external standards, issues, source code, and upstream projects;
   reject GitHub repository-file views used to serve project documentation.
5. Keep `make site` as the local preview/build entry point and the existing Pages workflow as the
   deployment path. No client-side Markdown execution, CDN, or external documentation host.

### Verification

- Independently enumerate intended files in tests rather than asserting only the generator's own
  returned list. Verify one HTML artifact per source and a nonzero crawl/link count.
- Exercise missing targets, bad fragments, path escapes, GitHub `/blob/` redirects, and a newly
  added root/nested Markdown file.
- Generate the real checkout twice into separate directories and compare artifacts for determinism.
- Run `make site`, inspect the generated `bugs.html` and catalogue, then require the Pages workflow
  to pass on the implementing commit.

## 2. Lead with the current-directory defaults — #45

### Implementation

1. Rewrite the ordinary publisher and consumer paths in `README.md`, `docs/index.html`, and
   `docs/quickstart.md` around working directories:

   ```sh
   mkdir demo
   cd demo
   got init
   printf '# My public project\n' > README.md
   got add README.md
   got commit -m "first commit"
   got publish
   ```

   The identity portion works after #46; until then the executable harness must expose the missing
   global-identity behavior as RED rather than hiding it with `--user`.
2. Show consumer commands from the inferred clone directory after #46: `got clone 'gotp1:…'`, `cd`
   into the reported directory, `got pull`, and the relevant monitoring commands. Explain the short
   `got1` repository identity, sequence, and `share gotp1:` line without requiring Git-object,
   torrent, DHT, or daemon-IPC knowledge.
3. Move repository selection and identity overrides into an advanced/second-checkout subsection.
   An explicit `--repo` is appropriate when demonstrating control of a checkout from elsewhere, not
   as the default idiom. `--user` remains an explicit repository-local override, not a prerequisite.
4. Apply the same distinction to `docs/seeding.md` and `skills/got/SKILL.md`: simple decision path
   first, complete flag/reference material later. Preserve expert details and security boundaries.
5. Do not silently change daemon, discovery, tracker, or network defaults to make a shorter command.
   Hermetic tests may use isolated state/cache and explicitly documented test-only discovery and
   listener controls; those controls belong in a labeled loopback recording, not the public default
   recipe.

### Verification

- Execute the exact ordinary `init/add/commit/publish/pull` command forms with the process working
  directory set to the repository. Repeat repository discovery from a nested subdirectory.
- Run with canonical Git available and with Git absent from `PATH`; both must leave an ordinary Git
  repository and equivalent user-visible outcome.
- Add documentation checks that reject `--repo` and `--user` in designated beginner blocks while
  retaining them in advanced/reference blocks.
- Verify the recorded share line is the one consumed by the clone and that the retained checkout
  passes canonical `git fsck --strict`.

## 3. Match Git identity and clone conventions — #46

### Identity resolution

1. Introduce one identity-resolution path inside `internal/gitlocal` and use it for commit, tag,
   merge, and rebase signatures. Do not patch only `got commit` while the other commit-writing
   operations still invent or lose identity.
2. Match canonical Git's relevant precedence, resolving name and email independently:

   1. an explicit per-command author override where the existing CLI provides one;
   2. `GIT_AUTHOR_NAME` / `GIT_AUTHOR_EMAIL` when set;
   3. repository-local `user.name` / `user.email`;
   4. global Git config: `$GIT_CONFIG_GLOBAL` when set, otherwise XDG config followed by
      `$HOME/.gitconfig`, with the later file winning per key.

   For the normal two-file global lookup, use `$XDG_CONFIG_HOME/git/config`, or
   `$HOME/.config/git/config` when XDG is unset, then `$HOME/.gitconfig`. Honor Git's `/dev/null`
   disable convention for `GIT_CONFIG_GLOBAL`. Test partial values across sources instead of
   requiring each source to contain a complete pair.
3. Use go-git's Git-config parser and a small explicit loader/merge layer. Do not blindly substitute
   `ConfigScoped(GlobalScope)` or deprecated `config.LoadConfig`: the vendored loader returns the
   first global file it opens and therefore does not by itself prove Git's XDG-plus-`.gitconfig`
   precedence. Do not add a canonical-Git subprocess dependency to the pure-Go engine.
4. Keep `got init --user` as an explicit write to repository-local config. Without it, `got init`
   must not invent or overwrite identity; subsequent commit-writing commands resolve the user's
   existing Git configuration. Missing identity remains an actionable error.
5. Use canonical Git's `git var GIT_AUTHOR_IDENT` and real commits as the parity judge. Document any
   deliberately unsupported config feature narrowly; do not claim full Git-config support from an
   identity-only resolver. The canonical engine continues to inherit Git's native semantics.

### Clone destination

1. Let `cloneLocation` accept a locator with no destination. Resolve the locator syntactically/local-
  document first, then call `source.RepositoryOf(location)` and use the validated `got1` repository
  ID as the destination directory.
2. Apply this rule uniformly to repository IDs, packed links, magnets, pointer files, torrent files,
  and `follow:` forms, whether supplied positionally or through locator flags. Pointer/torrent reads
  are local only; destination inference must not perform network discovery.
3. Never use magnet `dn`, a snapshot filename, a pointer basename, or other untrusted display text as
  a path. The canonical ID contains no path separators and gives all locators for one repository the
  same predictable directory. If no valid repository ID can be derived, fail before transfer and ask
  for an explicit destination.
4. Preserve an explicit destination byte-for-byte. Reject empty or extra positional arguments and
  retain the existing Git/local-backend checks for an existing or unusable destination. Ensure the
  canonical `git clone` and `cloneWithoutGit` branches receive exactly the same computed target.
5. Update clone usage/help, README, quickstart, landing page, and agent skill. Print/use the actual
  target in the real transcript so the reader knows where to `cd`.

### Verification

- Cover environment-over-local, local-over-global, `.gitconfig`-over-XDG, XDG-only,
  `GIT_CONFIG_GLOBAL`, partial name/email merging, missing identity, and explicit `--user` override.
- Run parity tests with and without Git on `PATH`, including merge/rebase/tag identity paths.
- Exercise omitted destinations for every locator form through both clone engines; verify `origin`,
  checked-out HEAD, and `git fsck`. Add collisions and malformed-locator cases.

## 4. Generate terminal examples from real executions — #47

### Implementation

1. Extend the existing documentation harness to record named examples as structured events: stable
  example ID, working-directory role, argv/command display, exit status, stdout/stderr, and output.
  A command and its output must be emitted by the same execution wrapper, not assembled in separate
  documentation steps.
2. Reuse captured values across events. For example, the exact `share gotp1:` token printed by the
  publisher must be the token passed to the consumer. Dynamic repository IDs, hashes, ports, PIDs,
  and temporary paths need explicit recorder normalization/capture rules; never manually replace an
  excerpt with plausible output.
3. Store the real recording/index in a form `cmd/gotdocs` can render without running network jobs
  during Pages deployment. Generate the quickstart transcript and named excerpts for README,
  `docs/quickstart.md`, and `docs/index.html` from that single source. Provide a regeneration/check
  command so stale checked-in generated content fails locally and in CI.
4. Extend `internal/e2e/documentation_test.go` to replay the harness and validate every named current
  example's command, expected status, and output correspondence. A nonzero expected example, such
  as diverged pull or read-only push, must be labeled and asserted as an expected failure.
5. Add one terminal renderer for Markdown and landing-page HTML: command lines use the decorative
   `jon@thewall:~$` prompt as a Game of Thrones/messenger-raven Easter egg and a distinct command
   style; output lines have no prompt and a separate output style. Prompts and cursors are never part
   of the recorded output or copied command. Use semantic command/output spans, a keyboard-scrollable
   `<pre><code>` container, the reviewed `#282a36` / `#f8f8f2` / `#50fa7b` palette, and scoped CSS
   without universal `!important` resets. Preserve long locators without inserting copyable whitespace.
   Apply the same component and CSS to every current quickstart/landing terminal example.
6. Inventory remaining console blocks on published pages. Current task examples must use named
  recordings. Command-only syntax blocks contain no fabricated output. Historical incident output
  must retain its issue/provenance label rather than masquerading as output from the current build.

### Verification

- Tests fail when a command changes but its excerpt does not, when output is attached to the wrong
  event, when a successful recording is replaced by invented text, or when an expected failure exits
  zero.
- Parse generated HTML and assert command/output classes, prompt placement, escaping, and absence of
  duplicated manually maintained landing-page output.
- Check copied locators and normalized values against the recording. Keep the complete real workflow
  E2E, including `git fsck`, rather than replacing it with snapshot-only assertions.

## 5. Put existing Git repositories and interoperability in the quickstart — #48

### Implementation

1. Add a short **Use an existing Git repository** path before advanced `got`-porcelain detail:

   ```sh
   cd existing-checkout
   got init
   got publish
   ```

   Explain that `got init` preserves the Git history and adds the repository's private signing key;
   it does not convert the checkout into a different format. The user's normal global Git identity
   supplies later commits after #46.
2. Add a real setup led by familiar Git commands for readers starting from scratch: `git init`, create
  a file, `git add`, `git commit`, then `got init` and `got publish`. Keep this distinct from the
  Git-optional `got init/add/commit` path.
3. Show continued publisher work with ordinary `git add` / `git commit` followed by `got publish`.
  Show a consumer using `git clone got::…`, `git fetch`, and `git pull --ff-only` with both binaries
  installed. Explain the pinned-versus-`follow:` origin and the read-only consumer boundary.
4. Keep authenticated `got push` / `git push` as the optional keyed-publisher workflow. State the
  canonical-Git and writable-daemon requirements where the reader needs them; do not imply that
  running `got init` on a consumer grants write access.
5. Update README, the landing page, `docs/quickstart.md`, `docs/git.md`, `docs/seeding.md`, and
  `skills/got/SKILL.md` with links to one canonical detailed procedure rather than divergent copies.
  Feed all command/output excerpts through #47.

### Verification

- Add a separate real E2E fixture created by canonical Git with a non-default branch name, existing
  local config/remote, multiple commits, and a tag. Record refs, config, status, and worktree before
  `got init`; assert they are preserved and the worktree remains usable.
- Run `got init` twice and assert the repository identity/key remains unchanged. Publish, make a new
  commit with Git, publish again, and verify a canonical Git consumer fetches and fast-forwards.
- Exercise the existing repository through the pure-Go engine as well as the canonical engine;
  validate refs/log agreement and `git fsck --strict` after writes.
- Assert that a consumer without the signing key cannot push, while the documented key-holding
  publisher path succeeds where push is shown.

## 6. Organize the website around topics and audiences — #49

### Information architecture

1. Replace the repeated file-index navigation with stable topic navigation: **Get started**,
   **Publish & seed**, **Consume**, **Use with Git**, **Operate**, **Concepts & security**, and
   **Reference**. The landing page links to these tasks directly.
2. Follow the categorized-index pattern used by <https://git-scm.com/docs>: short headings,
   focused link lists, and dedicated destination pages. Use task categories for **Quick start** and
   command categories such as **Setup and creation**, **Local changes**, **Sharing and updating**,
   **Daemon and cache operations**, and **Inspection and diagnostics** for **Reference**. Do not
   reproduce Git's command set; group the commands `got` actually provides.
3. Make `docs/quickstart.md` a short task index rather than a long procedure. Split its workflows
   into canonical `docs/quickstart/new-repository.md`, `existing-git.md`, `consumer.md`, and
   `push.md` pages. Each index item has a one-line outcome and links to exactly one focused page;
   prerequisites and troubleshooting shared by several tasks live in dedicated linked sections.
4. Define an explicit topic manifest in `internal/docsgen`. Each topic has a reader-facing title,
   audience, summary, and curated links to relevant generated source pages/sections. Reuse canonical
   rendered content; do not fork guides into generated copies that can drift.
5. Generate a topic landing page for each audience/goal and a concise topic overview page linking
   the complete journeys. Detailed source pages show breadcrumb/topic navigation and relevant next
   steps instead of every filename in the repository.
6. Classify `README` and the user guides as user documentation; deep-dive plans/research as design
   provenance; `AGENTS.md` and `skills/got/SKILL.md` as contributor/agent reference. Agent material
   remains rendered and reachable through **Reference → Agents & automation**, never as a primary
   user journey or an unexplained peer of getting-started guides.
7. Keep `documents.html` as a secondary **Source catalogue** for completeness/provenance. It is not
   the main navigation, home-page organizing principle, or primary meaning of "documentation".
8. Keep terminal rendering from #47 and complete source inventory from #44. Topic organization must
   not reintroduce GitHub `/blob/` redirects, omit Markdown sources, or duplicate command output.

### Verification

- Test the manifest for unique topics, known local destinations, valid fragments, and complete
  source reachability. Fail when a source has no classified route.
- Assert the quickstart index contains only concise task entries, all four focused destinations are
  separate HTML pages, and the former long procedure is absent from the index.
- Assert the reference index groups every dispatched CLI command exactly once by task, following the
  readable categorized-index model of <https://git-scm.com/docs> without inventing unsupported Git
  commands.
- Parse generated HTML and assert common topic navigation, task-led landing links, breadcrumbs, and
  the absence of the full file list from ordinary page sidebars.
- Assert `AGENTS.html` appears only in contributor/agent reference routes, while the source catalogue
  still contains every source required by #44.
- Crawl every generated page and verify topic navigation on narrow screens as well as desktop CSS.
- Confirm a new reader can reach installation, first publication, first clone, existing-Git usage,
  and troubleshooting in at most two links from the landing page without recognizing a filename.

## 7. Add the raven documentation identity — #50

### Implementation

1. Preserve the maintainer-supplied raven artwork in `assets/raven.svg` as the source of truth and
   copy it to `docs/assets/raven.svg`. Its layered-wing silhouette supplies the messenger identity.
   Record that provenance in the SVG; adapting accessibility and color schemes does not independently
   prove originality. Keep the deployed asset free of embedded raster, scripts, fonts, and external
   references.
2. Use explicit high-contrast light/dark fills so the icon remains legible at favicon size and in
   both color schemes. Include an SVG title/description where the image is meaningful; use empty
   alternative text when the adjacent `got` wordmark already names it.
3. Reference the local asset from `docs/index.html` and the generated page template: favicon,
   header/brand, and landing-page hero. Add Open Graph/Twitter metadata with the absolute deployed
   Pages image URL while keeping ordinary page references local.
4. Add the raven beside the project title in `README.md` with a repository-relative image path that
   the generator rewrites to the local asset. Keep the existing wordmark and task links primary.
5. Extend asset copying and validation in `internal/docsgen`; do not add an image service or external
   host dependency.

### Verification

- Parse the SVG as XML and check dimensions/view box, title/description, local-only references, and
  absence of scripts/external URLs.
- Assert every generated HTML page has a valid local favicon and branded navigation; assert the
  landing page/README image resolves to the copied raven asset.
- Check generated metadata and all image links during the normal full-site crawl.
- Inspect the rendered SVG at 16/32 pixels and desktop header/hero sizes in both color schemes.

## Delivery and gates

Implement as focused, issue-linked commits in dependency order: **#46 behavior first**, then
**#44 inventory**, **#48 existing-Git workflow**, **#45 default-first surfaces**, **#47 generated
terminal presentation**, **#49 topic-led navigation**, and **#50 raven identity** against the final
procedures. Small
test/documentation corrections within an issue belong with that issue; do not bundle protocol or
dependency changes.

For each implementation commit:

1. Capture the focused RED test, make the smallest implementation change, then rerun the original
   reproduction and focused test.
2. Regenerate documentation/site artifacts and run their inventory, link, fragment, and terminal
   correspondence checks.
3. Run `make build`, `make check`, `make e2e`, and `git diff --check`; run network/interop targets
   only when the changed path requires them.
4. Review the diff for fabricated output, stale protocol terminology, accidentally removed advanced
   reference material, missing Markdown pages, and GitHub document-content redirects.
5. Commit with the issue reference, push, and verify CI plus Pages. Close the issue with the commit
   hash and exact commands/results.

The complete set is done only when all seven issues have executable acceptance coverage, the ordinary
publisher/consumer and existing-Git procedures run without routine `--repo`/`--user`, every project
Markdown source is present as linked local HTML, readers navigate by topic rather than filename,
and CI/Pages confirm the final pushed commit.
