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
