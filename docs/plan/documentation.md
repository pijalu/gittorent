# Documentation and beginner-workflow execution plan

## Objective

Make `got` approachable to a reader with basic technical knowledge, while retaining precise
protocol and operational documentation for experts and a complete, efficient reference for agents.

This plan covers three connected products:

1. A publisher journey: initialise, commit, publish or push, keep seeding, monitor activity, and
   know exactly which locator to give to consumers.
2. A consumer journey: clone from the supplied locator, pull updates, rebase local changes when
   necessary, and monitor local seeding and transfer activity.
3. A documentation site that serves every project document as a formatted local page, plus an agent
   skill that covers the complete command and operational surface.

The ML-DSA-87-only protocol-v1 terminology is authoritative. Ed25519 is mentioned only as the
BEP-44 discovery signature mechanism. No legacy migration or compatibility workflow is documented.

## Audience and presentation rules

- Start each journey with the outcome, prerequisites, and the one command or value the reader needs
  next. Do not require familiarity with Git internals, BitTorrent info-hashes, DHTs, or daemon IPC.
- Distinguish **publisher** from **consumer**. A consumer does not possess the publisher's signing
  key and cannot write to someone else's repository.
- State what is foreground, what the daemon takes over, and whether a command needs canonical Git.
  Push is the exceptional workflow that requires Git and a writable publisher daemon; ordinary
  local Git operations, publication, clone, pull, rebase, and seeding do not.
- Every share instruction identifies the exact `share gotp1:…` output line to copy in full. Explain
  that it pins one publication and that the recorded `follow:` origin finds later publications.
- Every monitoring instruction says what healthy output means and which command diagnoses a stalled
  or unavailable transfer. Include `got daemon status`, `statistics`, `jobs`, and repository
  inspection where each is useful rather than as an unexplained command list.
- Console blocks are copied from real executions of the current binary. Use one coherent recorded
  publisher/consumer run where possible. Illustrative commands use `sh` blocks and explicit
  placeholders, never fabricated command output.
- README and the landing page remain concise. Detailed guides hold complete procedures and link to
  the relevant local section without requiring a GitHub redirect.

## Work items

### D1. Inventory and executable documentation checks

- Inventory every Markdown/document source, every dispatched CLI command, command help topic,
  environment variable, daemon operation, and user-facing workflow.
- Add a documentation test that enumerates dispatched commands and checks their coverage in the
  agent skill, including publish/serve/seed, push, clone/pull/rebase, daemon control, registry,
  jobs/statistics, remote operation, cache management, locator forms, discovery, and tracker policy.
- Add a generated-site test that enumerates all intended document sources, checks that each has a
  formatted HTML artifact, verifies local links and fragments, and rejects documentation links that
  redirect readers to `github.com/.../blob/...` content.
- Establish the current failures before implementing the generators or coverage changes.

### D2. Beginner publisher quickstart

Document and execute this path with isolated state and loopback networking:

1. Install or build both binaries and initialise a repository with a user identity.
2. Create a file, stage it, and commit it using `got` alone.
3. Publish and seed it; identify the repository ID, sequence, seeder address, and complete `share`
   line in the real output.
4. Tell the reader precisely what to send to a consumer and what not to send (never the private key
   or a machine-local pointer path as an off-host share mechanism).
5. Show an authenticated update through `got push`, including the one-time pointer-remote setup,
   canonical-Git requirement, and writable-daemon requirement. Keep ordinary `got publish` as the
   simpler alternative when working directly in the publisher checkout.
6. Show foreground seeding, automatic daemon takeover, explicit `got serve` recovery, and the
   commands used to monitor status, jobs, repositories, and uploaded/downloaded byte counts.
7. Exercise the documented procedure against real binaries and verify that a separate consumer can
   clone the exact shared publication.

### D3. Beginner consumer quickstart

Document and execute this path independently of the publisher's shell and cache:

1. Obtain the complete `share gotp1:…` line from the publisher and clone it into a chosen directory.
2. Explain the recorded `follow:` origin and demonstrate `got pull` receiving a later publication.
3. Make a local commit, create a diverging upstream publication, and demonstrate the documented
   `got rebase` remedy. Verify the resulting history with canonical Git as the interoperability
   judge; do not imply that a consumer can publish that rebase without the repository key.
4. Show how the consumer's daemon keeps verified content available and how to inspect transfer and
   seeding health with `got daemon status`, `statistics`, `jobs`, `got resolve`, and repository
   inspection.
5. Include the basic failure remedies: incomplete locator, offline publisher with no other seeder,
   unavailable discovery, diverged history, and the read-only boundary for another person's
   repository.

### D4. Complete local documentation site

- Add a small, deterministic static documentation generator with a local preview/test command.
  Markdown sources remain canonical; generation happens for local preview and in the Pages workflow.
  Do not rely on client-side Markdown execution, a CDN, or a third-party documentation host.
- Render `README.md`, `AGENTS.md`, `docs/**/*.md` (including plan and research-provenance documents),
  `skills/got/SKILL.md`, and the project license into linked, formatted local HTML pages. Preserve
  the existing landing page's visual design and make its documentation catalogue comprehensive.
- Rewrite relative Markdown links and anchors to their generated local HTML targets. Include a
  persistent document index, readable typography, navigation back to the landing page and catalogue,
  and clear source/provenance labels for historical or normative documents.
- Update the Pages workflow to generate and validate the complete artifact before deployment. Keep
  deployment configuration and permissions intact.
- Replace GitHub-content documentation redirects with local pages. External standards, source-code,
  issue, and upstream-project links may remain external; project documentation must not redirect.
- Run an automated crawl of the generated artifact and an HTML/link validation pass. Report the
  number of source documents and rendered pages actually checked.

### D5. Complete agent skill

- Reorganise `skills/got/SKILL.md` as an agent-optimised operating manual: safety boundaries first,
  decision trees, concise command matrices, required setup, exact output fields, state/cache/daemon
  ownership, and actionable errors.
- Cover every command and operational feature, including remote daemon TLS/authentication and
  resource controls, authenticated push boundaries, all locators, discovery/tracker controls,
  offline/direct mode, cache/prune behaviour, and test/release commands where agents work in a
  checkout.
- Document the v1 identity/signature rules and the separation between discovery availability and
  ML-DSA-87 content authenticity.
- Prefer exact, parseable examples and command-selection rules over beginner prose; link to local
  deep-dive sources for rationale. Ensure an agent can choose a complete workflow without
  rediscovering flags from source code.

## Validation and delivery

1. Run focused documentation/generator tests and real publisher/consumer workflow reproductions.
2. Build and crawl the complete Pages artifact locally; check every internal link and all requested
   console transcripts against their recorded runs.
3. Run `make build`, `make check`, `make e2e`, formatting, and `git diff --check`.
4. Audit the final diff for superseded protocol references, legacy migration instructions,
   fabricated transcripts, missing documents, and GitHub-content redirects.
5. Commit the documentation/site/skill work separately from the preceding protocol refactor, push
   `main`, and verify `HEAD == origin/main` with a clean working tree.

## Acceptance criteria

- A beginner can follow the publisher and consumer journeys without inferring a missing step.
- The publisher knows exactly what to share; both roles know how to keep seeding and monitor it.
- Push requirements and consumer write boundaries are explicit and demonstrated.
- All intended project documents have clear formatted local Pages artifacts and working local
  links; no project-document link sends the reader to GitHub for content.
- The agent skill covers the complete current feature set and preserves security boundaries.
- Automated coverage/link checks and all repository gates pass, with results recorded in the commit
  evidence rather than inferred from inspection.
