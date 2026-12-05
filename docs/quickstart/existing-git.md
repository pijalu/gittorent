# Publish an existing Git repository

Keep your existing checkout, history, branches, tags, remotes, and Git workflow. `got` adds signed
publication state; it does not replace the repository with another format.

## 1. Open an existing checkout

```sh
cd existing-checkout
```

To create a realistic practice checkout with Git first, use this setup instead:

```sh
git init -b trunk existing-checkout
cd existing-checkout
printf '# Public project\n' > README.md
git add README.md
git commit -m "initial Git commit"
```

## 2. Add got without replacing Git

```sh
got init
```

<!-- GOT_TERMINAL:existing-git-init -->
<div class="terminal" data-terminal-id="existing-git-init" data-expected-status="0"><div class="terminal-meta"><span><strong>Add got to the existing Git checkout</strong> · <code>existing-git-init</code> · existing Git publisher</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for existing-git-init">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal existing-git-init"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got init</span></span>
<span class="terminal-line terminal-output">repository got1enu7fdajw4mazyg3drqihocph5alhc56j7oi4jdjjgmatzjlccpoqdzsmvsjqb42ugnfwl7nre3lpadnqv7gyy5gvq2ab4hkvflu56mipu7fod5abmsm37ayzidk7wc6</span>
<span class="terminal-line terminal-output">key /work/existing/.git/got/keys/repository.mldsa87.pem</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>
<!-- /GOT_TERMINAL -->

`got init` is additive and idempotent: running it again reuses the repository identity. It does not
rewrite refs, replace `.git/config`, clean the worktree, or create a commit. Your normal local or
global Git identity continues to supply later commit authorship.

Back up `.git/got/keys/` privately. The `got1` repository ID is safe to share; the ML-DSA-87 private
key is not.

## 3. Continue using Git, then publish

```sh
printf '\nPublic release notes.\n' >> README.md
git add .
git commit -m "prepare public release"
got publish
```

<!-- GOT_TERMINAL:existing-git-publish -->
<div class="terminal" data-terminal-id="existing-git-publish" data-expected-status="0"><div class="terminal-meta"><span><strong>Publish the existing Git repository</strong> · <code>existing-git-publish</code> · existing Git publisher</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for existing-git-publish">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal existing-git-publish"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got publish --listen 127.0.0.1:0 --offline --no-tracker</span></span>
<span class="terminal-line terminal-output">share gotp1:ASNp8owJtxgM4NscYIO4Tz9As4u-T9yOJGlJmAnlKxCe6A8yZWSYB5qhmlsv7Yk2t4BthX5sY6asNADw6qlXTvmIfT5XD6ALJM38GMoGr9heAZParjSCIBNh7dIQMqMcDL-sh5AbAQR_AAAB6SU</span>
<span class="terminal-line terminal-output">repository got1enu7fdajw4mazyg3drqihocph5alhc56j7oi4jdjjgmatzjlccpoqdzsmvsjqb42ugnfwl7nre3lpadnqv7gyy5gvq2ab4hkvflu56mipu7fod5abmsm37ayzidk7wc6</span>
<span class="terminal-line terminal-output">sequence 1</span>
<span class="terminal-line terminal-output">chunks 1 (new 1, already staged 0)</span>
<span class="terminal-line terminal-output">infohash 93daae3482201361edd21032a31c0cbfac87901b</span>
<span class="terminal-line terminal-output">magnet magnet:?xt=urn:btih:93daae3482201361edd21032a31c0cbfac87901b&amp;dn=got1enu7fdajw4mazyg3drqihocph5alhc56j7oi4jdjjgmatzjlccpoqdzsmvsjqb42ugnfwl7nre3lpadnqv7gyy5gvq2ab4hkvflu56mipu7fod5abmsm37ayzidk7wc6.1.snapshot.json&amp;xl=10438&amp;x.pe=127.0.0.1:59685</span>
<span class="terminal-line terminal-output">pointer /work/existing/.git/got/pointer.json</span>
<span class="terminal-line terminal-output">seeders [127.0.0.1:59685]</span>
<span class="terminal-line terminal-output">serving; press ctrl-c to stop</span>
<span class="terminal-line terminal-output">to let someone else clone this repository, send them the line above starting with &#34;share&#34;</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>
<!-- /GOT_TERMINAL -->

Leave `got publish` running while a consumer clones. It publishes the allowed `refs/heads/*` and
`refs/tags/*`, signs the snapshot, writes `.git/got/pointer.json`, and seeds in the foreground. The
default branch, other branches, and annotated tags remain ordinary Git refs. Ctrl-C hands seeding to
the publisher daemon.

For later updates, use Git exactly as usual and run `got publish` again. Existing consumers can pull
the new sequence; new consumers need the current `share gotp1:` line.

## 4. Clone and update with canonical Git

On the same machine or shared filesystem, the default pointer provides a direct `got::` remote:

```sh
git clone 'got::/absolute/path/to/existing-checkout/.git/got/pointer.json' consumer
cd consumer
git fetch origin
git pull --ff-only
git fsck --strict
```

Between machines, prefer the publisher's complete `share gotp1:` line and use
[`got clone`](consumer.md); a pointer file contains machine-local paths. A got clone is also an
ordinary Git repository, so `git fetch`, `git pull`, `git log`, and `git fsck` work after cloning.

A consumer has no publisher signing key. Anonymous reads are public; writes are accepted only by the
publisher's authenticated daemon. If you maintain another authorized checkout, follow the
[authenticated push guide](push.md). Do not run `got init` in a consumer to bypass that boundary—it
creates a separate fork identity.

See [Git interoperability](../git.md) for remote syntax and environment controls, and the
[publishing guide](../seeding.md) for advanced listener, discovery, and cache settings.
