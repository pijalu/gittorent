# Bugs

## 1. GitHub Pages must contain the complete pre-rendered documentation

- Every Markdown document must be pre-rendered as HTML and included in the published site.
- Documentation links must not send readers to Markdown source files or other repository-file views on GitHub.
- Every documentation link must resolve to the corresponding local HTML page.

## 2. Documentation must teach the simple default workflow first

- Avoid advanced command-line flags such as `--repo` and `--user` in ordinary examples.
- By default, `got` must use the `.git` repository in the current working directory.
- Document repository and user overrides only in situations where they are actually required.
- The documentation must match the intended default behavior rather than making routine workflows look unusually complex.

## 3. The quickstart must be simpler and follow familiar Git conventions

- Show how to create a repository from scratch, add a file, and commit it without `--repo` or `--user`.
- Explain the key elements produced by that workflow without unnecessary technical detail.
- Keep the clone example simple: like `git clone`, it should derive the output directory from the repository name when no destination is specified.
- Document and honor the expectation that `got` reads the user's identity from `.gitconfig` instead of requiring a separate user flag.

## 4. Documentation examples must clearly distinguish commands from output

- Make the command typed by the user visually distinct from its output.
- Render command/output examples in an accurate, consistent terminal style.
- Ensure every shown command and its output match a real execution and each other.
- Apply this presentation consistently across the quickstart and the published site.

## 5. The quickstart must cover Git interoperability and existing repositories

- Show how to use `got` to publish or push an existing Git repository.
- Show a workflow in which `got` provides sharing and distribution while the user continues working with Git.
- Show how to use `got` directly with familiar Git commands and workflows.
- Keep these examples within the simple-first approach: ordinary defaults first, advanced overrides only when necessary.

## 6. The website must be organized around topics, not repository files

- Organize navigation around reader goals and audiences: getting started, publishing, consuming, existing Git repositories, operations, concepts/security, and reference.
- Build coherent topic pages rather than presenting a sorted list of Markdown filenames as the website structure.
- Make **Quick start** a short task index: each item, such as **Publish an existing Git repository**, opens a dedicated focused page.
- Split new-repository, existing-Git, consumer, and advanced push workflows into separate pages instead of one long quickstart.
- Follow the [Git documentation style](https://git-scm.com/docs): concise categorized indexes, descriptive headings, focused destination pages, and a separately grouped command reference.
- Do not present contributor/agent instructions such as `AGENTS.md` as ordinary user documentation.
- Keep source provenance and a secondary source catalogue available without making them the primary navigation.
- Preserve complete local rendering and working links while ensuring readers can find tasks without knowing the repository layout.

## 7. Give got a recognizable raven icon

- Create an original stylized raven icon for `got`, playing on goth/GOT and ravens as messengers.
- Use the local SVG for the favicon, site brand, landing page, and appropriate README/social presentation.
- Keep the icon readable in light and dark themes, accessible, and secondary to the task-led documentation.
- Do not depend on external image hosts or copy an existing show, project, or vendor mark.
