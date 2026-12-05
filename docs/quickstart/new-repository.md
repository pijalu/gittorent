# Create a new repository

Use this path when starting a public project from scratch. These commands need `got`, but not a
`git` executable. Run them in order from an empty project directory.

## 1. Create the checkout

```sh
mkdir demo
cd demo
got init
```

<!-- GOT_TERMINAL:publisher-init -->
<div class="terminal" data-terminal-id="publisher-init" data-expected-status="0"><div class="terminal-meta"><span><strong>Initialise a new repository</strong> · <code>publisher-init</code> · publisher</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for publisher-init">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal publisher-init"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got init</span></span>
<span class="terminal-line terminal-output">repository got1ml7ypvsdozmnivsvv2r67ehqqcqkcanmppi66yf6hwxyefg7haktsk27wti6p2quuukwqrotjlasotete3w7nj63tta7kxyc5iardm3pmlbkege653cjja3avuk3deu7</span>
<span class="terminal-line terminal-output">key /work/publisher/.git/got/keys/repository.mldsa87.pem</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>
<!-- /GOT_TERMINAL -->

`got init` creates an ordinary `.git` repository and got's signing keys. Its `repository got1…`
line is the public repository identity. The private key stays under `.git/got/keys/`; back it up
privately and never commit or share it.

A commit uses `user.name` and `user.email` from repository-local or global Git config. If Git has
never been configured on this machine, set your normal global identity once:

```sh
git config --global user.name "Your Name"
git config --global user.email "you@example.com"
```

That setup command needs Git; the repository workflow below does not. `got init --user` and
`got commit --author` are optional overrides, not routine requirements.

## 2. Add and commit a file

```sh
printf '# My public project\n' > README.md
got add README.md
got commit -m "first commit"
```

<!-- GOT_TERMINAL:publisher-commit -->
<div class="terminal" data-terminal-id="publisher-commit" data-expected-status="0"><div class="terminal-meta"><span><strong>Commit with global Git identity</strong> · <code>publisher-commit</code> · publisher</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for publisher-commit">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal publisher-commit"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got commit -m &#39;first commit&#39;</span></span>
<span class="terminal-line terminal-output">452b6bb06b070a70fc41d26a7d238cce624831b9</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>
<!-- /GOT_TERMINAL -->

The commit ID identifies this exact revision. `got status`, `got log --oneline`, and `got diff`
work in the same current directory.

## 3. Publish and share

```sh
got publish
```

<!-- GOT_TERMINAL:publisher-publish -->
<div class="terminal" data-terminal-id="publisher-publish" data-expected-status="0"><div class="terminal-meta"><span><strong>Publish and share sequence 1 (loopback recording)</strong> · <code>publisher-publish</code> · publisher</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for publisher-publish">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal publisher-publish"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got publish --listen 127.0.0.1:0 --offline --no-tracker</span></span>
<span class="terminal-line terminal-output">share gotp1:AWL_h9ZDdljUVlWuo--Q8ICgoQGse9HvYL49r4IU3zgVOStftNHn6hSlFWhF00rBJ0yTJu32p9ucwfVfAuoBEbNvYsKiGJ7uxJSDYK0VsZKfAcbg0Ifx9W_uEcsYp8uVYi0NYo3OAQR_AAAB6QM</span>
<span class="terminal-line terminal-output">repository got1ml7ypvsdozmnivsvv2r67ehqqcqkcanmppi66yf6hwxyefg7haktsk27wti6p2quuukwqrotjlasotete3w7nj63tta7kxyc5iardm3pmlbkege653cjja3avuk3deu7</span>
<span class="terminal-line terminal-output">sequence 1</span>
<span class="terminal-line terminal-output">chunks 1 (new 1, already staged 0)</span>
<span class="terminal-line terminal-output">infohash c6e0d087f1f56fee11cb18a7cb95622d0d628dce</span>
<span class="terminal-line terminal-output">magnet magnet:?xt=urn:btih:c6e0d087f1f56fee11cb18a7cb95622d0d628dce&amp;dn=got1ml7ypvsdozmnivsvv2r67ehqqcqkcanmppi66yf6hwxyefg7haktsk27wti6p2quuukwqrotjlasotete3w7nj63tta7kxyc5iardm3pmlbkege653cjja3avuk3deu7.1.snapshot.json&amp;xl=10436&amp;x.pe=127.0.0.1:59651</span>
<span class="terminal-line terminal-output">pointer /work/publisher/.git/got/pointer.json</span>
<span class="terminal-line terminal-output">seeders [127.0.0.1:59651]</span>
<span class="terminal-line terminal-output">serving; press ctrl-c to stop</span>
<span class="terminal-line terminal-output">to let someone else clone this repository, send them the line above starting with &#34;share&#34;</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>
<!-- /GOT_TERMINAL -->

Leave this foreground process running while the first consumer clones. It verifies the Git objects,
signs snapshot sequence 1, writes `.git/got/pointer.json`, prints a `share gotp1:` line, and starts
seeding. On Ctrl-C, the automatically started daemon takes over availability.

Send the complete `share gotp1:` line to the consumer. They copy only its `gotp1:` token into
[the clone guide](consumer.md). The link pins this publication; the clone records an origin that can
follow later sequences. Do not send private keys or daemon credentials.

For another change, run `got add`, `got commit`, and `got publish` again from this directory. Use
`got daemon status` and `got daemon statistics` in a second terminal to inspect seeding. The
[publishing guide](../seeding.md) covers listeners, discovery, pointer overrides, recovery, and
troubleshooting when the defaults are not sufficient.
