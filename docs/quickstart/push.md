# Push from a publisher checkout

This is an advanced publisher workflow, not a requirement for ordinary publication. The simpler
path is to commit in the registered source checkout and run `got publish` there.

Authenticated push requires all of the following:

- Git 2.40 or newer on the pushing machine and the publisher daemon host;
- a running publisher daemon registered with the source checkout;
- the repository's ML-DSA-87 private key in that registered source, never in the consumer checkout.

From a directory containing the publisher's pointer file, create a second checkout and configure its
push remote once:

```sh
got clone --pointer /absolute/path/to/pointer.json publisher-checkout
cd publisher-checkout
git remote set-url origin 'got::/absolute/path/to/pointer.json'
```

Use your normal local or global Git identity, make a commit, and push the current branch:

```sh
printf 'publisher update\n' > update.txt
git add update.txt
git commit -m "publisher update"
got push origin main
```

<!-- GOT_TERMINAL:publisher-push -->
<div class="terminal" data-terminal-id="publisher-push" data-expected-status="0"><div class="terminal-meta"><span><strong>Push through the authenticated publisher daemon</strong> · <code>publisher-push</code> · second publisher</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for publisher-push">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal publisher-push"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got push origin main</span></span>
<span class="terminal-line terminal-output">To got::/work/publisher/.git/got/pointer.json</span>
<span class="terminal-line terminal-output">   452b6bb..6e32d5d  main -&gt; main</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>
<!-- /GOT_TERMINAL -->

The daemon checks the update, signs the next sequence, rewrites the pointer, and seeds the new
publication. Consumers then run `got pull` or `git pull`.

A stranger's checkout receives a read-only refusal. Deleting refs and non-fast-forward updates are
denied by default. `got init` in that checkout creates a different fork identity; it does not grant
permission. See [Git interoperability](../git.md) and the
[daemon operations guide](../seeding.md#7b-the-daemon-seeding-that-outlives-your-terminal) for
remote administration and explicit policy overrides.
