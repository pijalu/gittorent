# Quickstart: real terminal recording

Every example below is generated from `docs/terminal-recording.json`. Each event records its stable
ID, working-directory role, argv, exit status, stdout, stderr, and combined output in one execution
wrapper. Commands are never paired with output from a different run. Expected failures are labeled
with their asserted nonzero status.

The workflow uses an isolated global Git identity, caches, and daemon state. Loopback listener and
discovery flags are test-only; ordinary commands otherwise use the current directory and inferred
clone destination. The recorder replaces only the temporary filesystem root with `/work` in displayed
commands and output. Dynamic values remain the actual captured values; comparison fingerprints apply
the documented normalization rules in the JSON recording. The consumer clone receives the exact
`gotp1:` token printed by the publisher.

Rebuild and re-execute the recording, then regenerate all excerpts, with:

```sh
make record-terminals
```

Check the checked-in recording and every generated excerpt without changing them:

```sh
make terminals-check
```

Re-execute all 40 workflows and compare their normalized fingerprints without changing the checked-in
recording (this also runs automatically as part of `make e2e`):

```sh
make record-terminals-check
```

The final Git integrity checks intentionally produce no output on success. The decorative
`jon@thewall:~$` prompt is not captured output and is excluded when copying a command.

<!-- GOT_TERMINAL_TRANSCRIPT -->

## Print the got version

Working-directory role: `publisher`.

<div class="terminal" data-terminal-id="publisher-version" data-expected-status="0"><div class="terminal-meta"><span><strong>Print the got version</strong> · <code>publisher-version</code> · publisher</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for publisher-version">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal publisher-version"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got version</span></span>
<span class="terminal-line terminal-output">got v0.1.2-168-gbdbc868-dirty</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Initialise a new repository

Working-directory role: `publisher`.

<div class="terminal" data-terminal-id="publisher-init" data-expected-status="0"><div class="terminal-meta"><span><strong>Initialise a new repository</strong> · <code>publisher-init</code> · publisher</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for publisher-init">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal publisher-init"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got init</span></span>
<span class="terminal-line terminal-output">repository got1ml7ypvsdozmnivsvv2r67ehqqcqkcanmppi66yf6hwxyefg7haktsk27wti6p2quuukwqrotjlasotete3w7nj63tta7kxyc5iardm3pmlbkege653cjja3avuk3deu7</span>
<span class="terminal-line terminal-output">key /work/publisher/.git/got/keys/repository.mldsa87.pem</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Stage the first file

Working-directory role: `publisher`.

<div class="terminal" data-terminal-id="publisher-add" data-expected-status="0"><div class="terminal-meta"><span><strong>Stage the first file</strong> · <code>publisher-add</code> · publisher</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for publisher-add">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal publisher-add"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got add README.md</span></span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Commit with global Git identity

Working-directory role: `publisher`.

<div class="terminal" data-terminal-id="publisher-commit" data-expected-status="0"><div class="terminal-meta"><span><strong>Commit with global Git identity</strong> · <code>publisher-commit</code> · publisher</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for publisher-commit">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal publisher-commit"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got commit -m &#39;first commit&#39;</span></span>
<span class="terminal-line terminal-output">452b6bb06b070a70fc41d26a7d238cce624831b9</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Discover the repository from a nested directory

Working-directory role: `publisher/docs/guide`.

<div class="terminal" data-terminal-id="publisher-status-nested" data-expected-status="0"><div class="terminal-meta"><span><strong>Discover the repository from a nested directory</strong> · <code>publisher-status-nested</code> · publisher/docs/guide</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for publisher-status-nested">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal publisher-status-nested"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got status</span></span>
<span class="terminal-line terminal-output">nothing to commit, working tree clean</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Publish and share sequence 1 (loopback recording)

Working-directory role: `publisher`.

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

## Clone the exact shared token with an inferred destination

Working-directory role: `consumer root`.

<div class="terminal" data-terminal-id="consumer-clone" data-expected-status="0"><div class="terminal-meta"><span><strong>Clone the exact shared token with an inferred destination</strong> · <code>consumer-clone</code> · consumer root</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for consumer-clone">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal consumer-clone"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got clone --offline --no-tracker gotp1:AWL_h9ZDdljUVlWuo--Q8ICgoQGse9HvYL49r4IU3zgVOStftNHn6hSlFWhF00rBJ0yTJu32p9ucwfVfAuoBEbNvYsKiGJ7uxJSDYK0VsZKfAcbg0Ifx9W_uEcsYp8uVYi0NYo3OAQR_AAAB6QM</span></span>
<span class="terminal-line terminal-output">Cloning into &#39;got1ml7ypvsdozmnivsvv2r67ehqqcqkcanmppi66yf6hwxyefg7haktsk27wti6p2quuukwqrotjlasotete3w7nj63tta7kxyc5iardm3pmlbkege653cjja3avuk3deu7&#39;...</span>
<span class="terminal-line terminal-output">remote origin got::follow:gotp1:AWL_h9ZDdljUVlWuo--Q8ICgoQGse9HvYL49r4IU3zgVOStftNHn6hSlFWhF00rBJ0yTJu32p9ucwfVfAuoBEbNvYsKiGJ7uxJSDYK0VsZKfAcbg0Ifx9W_uEcsYp8uVYi0NYo3OAQR_AAAB6QM</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Inspect the follow origin

Working-directory role: `consumer`.

<div class="terminal" data-terminal-id="consumer-remote" data-expected-status="0"><div class="terminal-meta"><span><strong>Inspect the follow origin</strong> · <code>consumer-remote</code> · consumer</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for consumer-remote">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal consumer-remote"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got remote</span></span>
<span class="terminal-line terminal-output">origin	got::follow:gotp1:AWL_h9ZDdljUVlWuo--Q8ICgoQGse9HvYL49r4IU3zgVOStftNHn6hSlFWhF00rBJ0yTJu32p9ucwfVfAuoBEbNvYsKiGJ7uxJSDYK0VsZKfAcbg0Ifx9W_uEcsYp8uVYi0NYo3OAQR_AAAB6QM</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Pull in the inferred current checkout

Working-directory role: `consumer`.

<div class="terminal" data-terminal-id="consumer-pull" data-expected-status="0"><div class="terminal-meta"><span><strong>Pull in the inferred current checkout</strong> · <code>consumer-pull</code> · consumer</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for consumer-pull">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal consumer-pull"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got pull</span></span>
<span class="terminal-line terminal-output">Already up to date.</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Inspect daemon seeding after foreground handoff

Working-directory role: `publisher`.

<div class="terminal" data-terminal-id="publisher-daemon-status" data-expected-status="0"><div class="terminal-meta"><span><strong>Inspect daemon seeding after foreground handoff</strong> · <code>publisher-daemon-status</code> · publisher</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for publisher-daemon-status">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal publisher-daemon-status"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got daemon status</span></span>
<span class="terminal-line terminal-output">daemon running: pid 64076, version v0.1.2-168-gbdbc868-dirty, protocol 1, uptime 0s</span>
<span class="terminal-line terminal-output">trackers: disabled</span>
<span class="terminal-line terminal-output">swarm: listening on 127.0.0.1:59650</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Inspect verified consumer transfer totals

Working-directory role: `consumer`.

<div class="terminal" data-terminal-id="consumer-daemon-statistics" data-expected-status="0"><div class="terminal-meta"><span><strong>Inspect verified consumer transfer totals</strong> · <code>consumer-daemon-statistics</code> · consumer</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for consumer-daemon-statistics">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal consumer-daemon-statistics"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got daemon statistics</span></span>
<span class="terminal-line terminal-output">verified downloaded 0 B, uploaded 0 B; repositories 1, torrents 1, peers 0, announces 1, tracker_announcing 0</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Inspect the verified cache

Working-directory role: `consumer`.

<div class="terminal" data-terminal-id="consumer-cache-info" data-expected-status="0"><div class="terminal-meta"><span><strong>Inspect the verified cache</strong> · <code>consumer-cache-info</code> · consumer</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for consumer-cache-info">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal consumer-cache-info"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got cache info</span></span>
<span class="terminal-line terminal-output">cache /work/consumer-cache</span>
<span class="terminal-line terminal-output">chunks 1 packs 245 bytes</span>
<span class="terminal-line terminal-output">repositories 1 total 39796 bytes</span>
<span class="terminal-line terminal-output">repository got1ml7ypvsdozmnivsvv2r67ehqqcqkcanmppi66yf6hwxyefg7haktsk27wti6p2quuukwqrotjlasotete3w7nj63tta7kxyc5iardm3pmlbkege653cjja3avuk3deu7</span>
<span class="terminal-line terminal-output">  sequence 1</span>
<span class="terminal-line terminal-output">  snapshots 1 1</span>
<span class="terminal-line terminal-output">  bytes 39551</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Create an authorized second publisher checkout

Working-directory role: `work root`.

<div class="terminal" data-terminal-id="publisher-second-clone" data-expected-status="0"><div class="terminal-meta"><span><strong>Create an authorized second publisher checkout</strong> · <code>publisher-second-clone</code> · work root</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for publisher-second-clone">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal publisher-second-clone"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got clone --pointer /work/publisher/.git/got/pointer.json --peer 127.0.0.1:59650 --offline --no-tracker /work/publisher-checkout</span></span>
<span class="terminal-line terminal-output">Cloning into &#39;/work/publisher-checkout&#39;...</span>
<span class="terminal-line terminal-output">remote origin got::follow:/work/publisher/.git/got/pointer.json</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Configure the publisher push remote

Working-directory role: `second publisher`.

<div class="terminal" data-terminal-id="publisher-configure-push" data-expected-status="0"><div class="terminal-meta"><span><strong>Configure the publisher push remote</strong> · <code>publisher-configure-push</code> · second publisher</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for publisher-configure-push">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal publisher-configure-push"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">git remote set-url origin got::/work/publisher/.git/got/pointer.json</span></span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Stage a publisher update

Working-directory role: `second publisher`.

<div class="terminal" data-terminal-id="publisher-add-push" data-expected-status="0"><div class="terminal-meta"><span><strong>Stage a publisher update</strong> · <code>publisher-add-push</code> · second publisher</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for publisher-add-push">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal publisher-add-push"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got add pushed.txt</span></span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Commit the publisher update

Working-directory role: `second publisher`.

<div class="terminal" data-terminal-id="publisher-commit-push" data-expected-status="0"><div class="terminal-meta"><span><strong>Commit the publisher update</strong> · <code>publisher-commit-push</code> · second publisher</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for publisher-commit-push">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal publisher-commit-push"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got commit -m &#39;pushed commit&#39;</span></span>
<span class="terminal-line terminal-output">6e32d5d8094fc71e1579bd7e2661bf1d07fdb935</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Push through the authenticated publisher daemon

Working-directory role: `second publisher`.

<div class="terminal" data-terminal-id="publisher-push" data-expected-status="0"><div class="terminal-meta"><span><strong>Push through the authenticated publisher daemon</strong> · <code>publisher-push</code> · second publisher</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for publisher-push">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal publisher-push"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got push origin main</span></span>
<span class="terminal-line terminal-output">To got::/work/publisher/.git/got/pointer.json</span>
<span class="terminal-line terminal-output">   452b6bb..6e32d5d  main -&gt; main</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Pull sequence 2 with explicit loopback locators

Working-directory role: `consumer`.

<div class="terminal" data-terminal-id="consumer-pull-update" data-expected-status="0"><div class="terminal-meta"><span><strong>Pull sequence 2 with explicit loopback locators</strong> · <code>consumer-pull-update</code> · consumer</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for consumer-pull-update">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal consumer-pull-update"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got pull --pointer /work/publisher/.git/got/pointer.json --peer 127.0.0.1:59650 --offline --no-tracker</span></span>
<span class="terminal-line terminal-output">from 452b6bb</span>
<span class="terminal-line terminal-output">to 6e32d5d</span>
<span class="terminal-line terminal-output">ref refs/heads/main</span>
<span class="terminal-line terminal-output">fast-forward 452b6bb..6e32d5d</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Set a consumer-local commit name

Working-directory role: `consumer`.

<div class="terminal" data-terminal-id="consumer-config-name" data-expected-status="0"><div class="terminal-meta"><span><strong>Set a consumer-local commit name</strong> · <code>consumer-config-name</code> · consumer</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for consumer-config-name">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal consumer-config-name"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">git config user.name &#39;Documentation Consumer&#39;</span></span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Set a consumer-local commit email

Working-directory role: `consumer`.

<div class="terminal" data-terminal-id="consumer-config-email" data-expected-status="0"><div class="terminal-meta"><span><strong>Set a consumer-local commit email</strong> · <code>consumer-config-email</code> · consumer</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for consumer-config-email">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal consumer-config-email"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">git config user.email consumer@example.com</span></span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Stage a consumer-local commit

Working-directory role: `consumer`.

<div class="terminal" data-terminal-id="consumer-add-local" data-expected-status="0"><div class="terminal-meta"><span><strong>Stage a consumer-local commit</strong> · <code>consumer-add-local</code> · consumer</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for consumer-add-local">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal consumer-add-local"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got add local-note.txt</span></span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Commit consumer-local work

Working-directory role: `consumer`.

<div class="terminal" data-terminal-id="consumer-commit-local" data-expected-status="0"><div class="terminal-meta"><span><strong>Commit consumer-local work</strong> · <code>consumer-commit-local</code> · consumer</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for consumer-commit-local">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal consumer-commit-local"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got commit -m &#39;consumer note&#39;</span></span>
<span class="terminal-line terminal-output">ba0915d186a3bcf6d4cdca33f4ae2ebba7c260e0</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Stage another publisher update

Working-directory role: `second publisher`.

<div class="terminal" data-terminal-id="publisher-add-second" data-expected-status="0"><div class="terminal-meta"><span><strong>Stage another publisher update</strong> · <code>publisher-add-second</code> · second publisher</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for publisher-add-second">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal publisher-add-second"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got add pushed-again.txt</span></span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Commit another publisher update

Working-directory role: `second publisher`.

<div class="terminal" data-terminal-id="publisher-commit-second" data-expected-status="0"><div class="terminal-meta"><span><strong>Commit another publisher update</strong> · <code>publisher-commit-second</code> · second publisher</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for publisher-commit-second">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal publisher-commit-second"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got commit -m &#39;second pushed commit&#39;</span></span>
<span class="terminal-line terminal-output">645d7061aafd9eadd5c4a935f5200186a7084e9d</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Publish sequence 3 by authenticated push

Working-directory role: `second publisher`.

<div class="terminal" data-terminal-id="publisher-push-second" data-expected-status="0"><div class="terminal-meta"><span><strong>Publish sequence 3 by authenticated push</strong> · <code>publisher-push-second</code> · second publisher</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for publisher-push-second">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal publisher-push-second"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got push origin main</span></span>
<span class="terminal-line terminal-output">To got::/work/publisher/.git/got/pointer.json</span>
<span class="terminal-line terminal-output">   6e32d5d..645d706  main -&gt; main</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Expect a diverged pull to preserve local work

Working-directory role: `consumer`.

<div class="terminal expected-failure" data-terminal-id="consumer-diverged" data-expected-status="1"><div class="terminal-meta"><span><strong>Expect a diverged pull to preserve local work</strong> · <code>consumer-diverged</code> · consumer</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for consumer-diverged">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal consumer-diverged"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got pull --pointer /work/publisher/.git/got/pointer.json --peer 127.0.0.1:59650 --offline --no-tracker</span></span>
<span class="terminal-line terminal-output">got: main and the snapshot have diverged; run &#39;got pull --merge&#39; to create a merge commit, or &#39;got rebase&#39; to replay main onto it</span>
</code></pre><p class="terminal-status">Expected failure; actual exit status: 1; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Replay the local commit onto the publisher tip

Working-directory role: `consumer`.

<div class="terminal" data-terminal-id="consumer-rebase" data-expected-status="0"><div class="terminal-meta"><span><strong>Replay the local commit onto the publisher tip</strong> · <code>consumer-rebase</code> · consumer</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for consumer-rebase">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal consumer-rebase"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got rebase</span></span>
<span class="terminal-line terminal-output">rebased 1 commit(s) onto fc26b1c</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Expect an anonymous publisher write to fail

Working-directory role: `consumer`.

<div class="terminal expected-failure" data-terminal-id="consumer-read-only" data-expected-status="128"><div class="terminal-meta"><span><strong>Expect an anonymous publisher write to fail</strong> · <code>consumer-read-only</code> · consumer</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for consumer-read-only">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal consumer-read-only"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">git push got::/work/publisher/.git/got/pointer.json main</span></span>
<span class="terminal-line terminal-output">git-remote-got: rpc error: code = PermissionDenied desc = remote is read-only: the daemon serving this pointer does not accept pushes</span>
<span class="terminal-line terminal-output">fatal: Could not read from remote repository.</span>
<span class="terminal-line terminal-output"></span>
<span class="terminal-line terminal-output">Please make sure you have the correct access rights</span>
<span class="terminal-line terminal-output">and the repository exists.</span>
</code></pre><p class="terminal-status">Expected failure; actual exit status: 128; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Verify the rebased Git repository

Working-directory role: `consumer`.

<div class="terminal" data-terminal-id="consumer-fsck" data-expected-status="0"><div class="terminal-meta"><span><strong>Verify the rebased Git repository</strong> · <code>consumer-fsck</code> · consumer</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for consumer-fsck">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal consumer-fsck"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">git fsck --strict --no-dangling --no-progress</span></span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Seed the verified cache explicitly (loopback recording)

Working-directory role: `consumer`.

<div class="terminal" data-terminal-id="consumer-seed" data-expected-status="0"><div class="terminal-meta"><span><strong>Seed the verified cache explicitly (loopback recording)</strong> · <code>consumer-seed</code> · consumer</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for consumer-seed">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal consumer-seed"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got seed --listen 127.0.0.1:0 --offline --no-tracker</span></span>
<span class="terminal-line terminal-output">got: serving without announcing: discovery is off</span>
<span class="terminal-line terminal-output">cache /work/consumer-cache</span>
<span class="terminal-line terminal-output">torrents 4</span>
<span class="terminal-line terminal-output">seeders [127.0.0.1:59681 127.0.0.1:59681 127.0.0.1:59682 127.0.0.1:59682]</span>
<span class="terminal-line terminal-output">torrent 36d1db38aea654d1c9fc4f2e61fc555b3ff0b84d</span>
<span class="terminal-line terminal-output">torrent 47e1ded6bbce60ecac8ec5c4841981a3637f7562</span>
<span class="terminal-line terminal-output">torrent c6e0d087f1f56fee11cb18a7cb95622d0d628dce</span>
<span class="terminal-line terminal-output">torrent cbfc793a063dcf9f607ebbf6a2be959df7a226c5</span>
<span class="terminal-line terminal-output">serving; press ctrl-c to stop</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Stop publisher daemon seeding deliberately

Working-directory role: `publisher`.

<div class="terminal" data-terminal-id="publisher-daemon-stop" data-expected-status="0"><div class="terminal-meta"><span><strong>Stop publisher daemon seeding deliberately</strong> · <code>publisher-daemon-stop</code> · publisher</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for publisher-daemon-stop">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal publisher-daemon-stop"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got daemon stop</span></span>
<span class="terminal-line terminal-output">daemon stopped</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Recover recorded publications with got serve

Working-directory role: `publisher`.

<div class="terminal" data-terminal-id="publisher-serve" data-expected-status="0"><div class="terminal-meta"><span><strong>Recover recorded publications with got serve</strong> · <code>publisher-serve</code> · publisher</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for publisher-serve">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal publisher-serve"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got serve --listen 127.0.0.1:0 --offline --no-tracker</span></span>
<span class="terminal-line terminal-output">share gotp1:AWL_h9ZDdljUVlWuo--Q8ICgoQGse9HvYL49r4IU3zgVOStftNHn6hSlFWhF00rBJ0yTJu32p9ucwfVfAuoBEbNvYsKiGJ7uxJSDYK0VsZKfA5BTBROQE_SzexaFBRutXVuhurrKAQR_AAAB6SM</span>
<span class="terminal-line terminal-output">repository got1ml7ypvsdozmnivsvv2r67ehqqcqkcanmppi66yf6hwxyefg7haktsk27wti6p2quuukwqrotjlasotete3w7nj63tta7kxyc5iardm3pmlbkege653cjja3avuk3deu7</span>
<span class="terminal-line terminal-output">sequence 3</span>
<span class="terminal-line terminal-output">chunks 1 (new 0, already staged 1)</span>
<span class="terminal-line terminal-output">infohash 905305139013f4b37b1685051bad5d5ba1babaca</span>
<span class="terminal-line terminal-output">magnet magnet:?xt=urn:btih:905305139013f4b37b1685051bad5d5ba1babaca&amp;dn=got1ml7ypvsdozmnivsvv2r67ehqqcqkcanmppi66yf6hwxyefg7haktsk27wti6p2quuukwqrotjlasotete3w7nj63tta7kxyc5iardm3pmlbkege653cjja3avuk3deu7.3.snapshot.json&amp;xl=10498&amp;x.pe=127.0.0.1:59683</span>
<span class="terminal-line terminal-output">pointer /work/publisher/.git/got/pointer.json</span>
<span class="terminal-line terminal-output">seeders [127.0.0.1:59683]</span>
<span class="terminal-line terminal-output">publications [1 2 3]</span>
<span class="terminal-line terminal-output">serving; press ctrl-c to stop</span>
<span class="terminal-line terminal-output">to let someone else clone this repository, send them the line above starting with &#34;share&#34;</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Create a practice checkout with canonical Git

Working-directory role: `work root`.

<div class="terminal" data-terminal-id="existing-git-create" data-expected-status="0"><div class="terminal-meta"><span><strong>Create a practice checkout with canonical Git</strong> · <code>existing-git-create</code> · work root</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for existing-git-create">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal existing-git-create"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">git init -b trunk existing</span></span>
<span class="terminal-line terminal-output">Initialized empty Git repository in /work/existing/.git/</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Stage with canonical Git

Working-directory role: `existing Git publisher`.

<div class="terminal" data-terminal-id="existing-git-add" data-expected-status="0"><div class="terminal-meta"><span><strong>Stage with canonical Git</strong> · <code>existing-git-add</code> · existing Git publisher</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for existing-git-add">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal existing-git-add"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">git add README.md</span></span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Commit with canonical Git

Working-directory role: `existing Git publisher`.

<div class="terminal" data-terminal-id="existing-git-commit" data-expected-status="0"><div class="terminal-meta"><span><strong>Commit with canonical Git</strong> · <code>existing-git-commit</code> · existing Git publisher</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for existing-git-commit">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal existing-git-commit"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">git commit -m &#39;initial Git commit&#39;</span></span>
<span class="terminal-line terminal-output">[trunk (root-commit) 1186fab] initial Git commit</span>
<span class="terminal-line terminal-output"> 1 file changed, 1 insertion(+)</span>
<span class="terminal-line terminal-output"> create mode 100644 README.md</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Add got to the existing Git checkout

Working-directory role: `existing Git publisher`.

<div class="terminal" data-terminal-id="existing-git-init" data-expected-status="0"><div class="terminal-meta"><span><strong>Add got to the existing Git checkout</strong> · <code>existing-git-init</code> · existing Git publisher</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for existing-git-init">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal existing-git-init"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got init</span></span>
<span class="terminal-line terminal-output">repository got1enu7fdajw4mazyg3drqihocph5alhc56j7oi4jdjjgmatzjlccpoqdzsmvsjqb42ugnfwl7nre3lpadnqv7gyy5gvq2ab4hkvflu56mipu7fod5abmsm37ayzidk7wc6</span>
<span class="terminal-line terminal-output">key /work/existing/.git/got/keys/repository.mldsa87.pem</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Repeat additive got initialisation

Working-directory role: `existing Git publisher`.

<div class="terminal" data-terminal-id="existing-git-init-again" data-expected-status="0"><div class="terminal-meta"><span><strong>Repeat additive got initialisation</strong> · <code>existing-git-init-again</code> · existing Git publisher</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for existing-git-init-again">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal existing-git-init-again"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got init</span></span>
<span class="terminal-line terminal-output">repository got1enu7fdajw4mazyg3drqihocph5alhc56j7oi4jdjjgmatzjlccpoqdzsmvsjqb42ugnfwl7nre3lpadnqv7gyy5gvq2ab4hkvflu56mipu7fod5abmsm37ayzidk7wc6</span>
<span class="terminal-line terminal-output">key /work/existing/.git/got/keys/repository.mldsa87.pem</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Publish the existing Git repository

Working-directory role: `existing Git publisher`.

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

## Clone the publication with canonical Git

Working-directory role: `work root`.

<div class="terminal" data-terminal-id="existing-git-clone" data-expected-status="0"><div class="terminal-meta"><span><strong>Clone the publication with canonical Git</strong> · <code>existing-git-clone</code> · work root</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for existing-git-clone">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal existing-git-clone"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">git clone got::/work/existing/.git/got/pointer.json /work/existing-consumer</span></span>
<span class="terminal-line terminal-output">Cloning into &#39;/work/existing-consumer&#39;...</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

## Verify the canonical Git clone

Working-directory role: `existing Git consumer`.

<div class="terminal" data-terminal-id="existing-git-fsck" data-expected-status="0"><div class="terminal-meta"><span><strong>Verify the canonical Git clone</strong> · <code>existing-git-fsck</code> · existing Git consumer</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for existing-git-fsck">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal existing-git-fsck"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">git fsck --strict --no-dangling --no-progress</span></span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>

<!-- /GOT_TERMINAL_TRANSCRIPT -->
