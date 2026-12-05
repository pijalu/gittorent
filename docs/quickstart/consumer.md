# Clone and update a publication

Use this guide after a publisher sends you a complete `share gotp1:` line. Copy only the `gotp1:`
token, without the word `share`, truncation, or an ellipsis.

## 1. Clone

```sh
got clone 'gotp1:…'
```

<!-- GOT_TERMINAL:consumer-clone -->
<div class="terminal" data-terminal-id="consumer-clone" data-expected-status="0"><div class="terminal-meta"><span><strong>Clone the exact shared token with an inferred destination</strong> · <code>consumer-clone</code> · consumer root</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for consumer-clone">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal consumer-clone"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got clone --offline --no-tracker gotp1:AWL_h9ZDdljUVlWuo--Q8ICgoQGse9HvYL49r4IU3zgVOStftNHn6hSlFWhF00rBJ0yTJu32p9ucwfVfAuoBEbNvYsKiGJ7uxJSDYK0VsZKfAcbg0Ifx9W_uEcsYp8uVYi0NYo3OAQR_AAAB6QM</span></span>
<span class="terminal-line terminal-output">Cloning into &#39;got1ml7ypvsdozmnivsvv2r67ehqqcqkcanmppi66yf6hwxyefg7haktsk27wti6p2quuukwqrotjlasotete3w7nj63tta7kxyc5iardm3pmlbkege653cjja3avuk3deu7&#39;...</span>
<span class="terminal-line terminal-output">remote origin got::follow:gotp1:AWL_h9ZDdljUVlWuo--Q8ICgoQGse9HvYL49r4IU3zgVOStftNHn6hSlFWhF00rBJ0yTJu32p9ucwfVfAuoBEbNvYsKiGJ7uxJSDYK0VsZKfAcbg0Ifx9W_uEcsYp8uVYi0NYo3OAQR_AAAB6QM</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>
<!-- /GOT_TERMINAL -->

Like `git clone`, got chooses the destination when you omit it: the canonical `got1` repository ID.
The command prints that directory in its `Cloning into 'got1…'` line. This avoids using a display
name, pointer filename, or snapshot filename as an untrusted path. To choose your own destination,
append it explicitly: `got clone 'gotp1:…' consumer`.

The initial checkout is exactly the signed publication pinned by the link. Its `origin` includes a
`follow:` marker so later updates can discover a newer sequence and fall back to the original pin.

## 2. Enter and inspect the checkout

Change to the repository-ID directory printed by clone (or your explicit destination), then run:

```sh
got remote
got log --oneline -1
```

With Git installed, `git status`, `git log`, and `git fsck --strict` work too. No publisher private
key is transferred, so this checkout cannot publish over the publisher's identity.

## 3. Pull later publications

```sh
got pull
```

<!-- GOT_TERMINAL:consumer-pull -->
<div class="terminal" data-terminal-id="consumer-pull" data-expected-status="0"><div class="terminal-meta"><span><strong>Pull in the inferred current checkout</strong> · <code>consumer-pull</code> · consumer</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for consumer-pull">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal consumer-pull"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got pull</span></span>
<span class="terminal-line terminal-output">Already up to date.</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>
<!-- /GOT_TERMINAL -->

`Already up to date.` is a successful no-op. If your local commits and the publisher have diverged,
`got pull` records the new origin tip without discarding your work. Choose one reconciliation:

```sh
got rebase
# Or retain both histories instead:
got pull --merge
```

<!-- GOT_TERMINAL:consumer-diverged -->
<div class="terminal expected-failure" data-terminal-id="consumer-diverged" data-expected-status="1"><div class="terminal-meta"><span><strong>Expect a diverged pull to preserve local work</strong> · <code>consumer-diverged</code> · consumer</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for consumer-diverged">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal consumer-diverged"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got pull --pointer /work/publisher/.git/got/pointer.json --peer 127.0.0.1:59650 --offline --no-tracker</span></span>
<span class="terminal-line terminal-output">got: main and the snapshot have diverged; run &#39;got pull --merge&#39; to create a merge commit, or &#39;got rebase&#39; to replay main onto it</span>
</code></pre><p class="terminal-status">Expected failure; actual exit status: 1; <span class="terminal-copy-status" aria-live="polite"></span></p></div>
<!-- /GOT_TERMINAL -->

Rebase preserves authors and messages but creates new local commit IDs. Neither option grants write
permission for the upstream repository.

## 4. Monitor or re-seed verified content

Clone and pull register the verified cache with your local daemon. Useful checks are:

```sh
got daemon status
got daemon statistics
got daemon jobs list
got cache info
```

Zero peers while idle is healthy. `got seed` explicitly serves everything in the selected cache;
Ctrl-C hands that work to the daemon. If no peer is reachable, ask the publisher to run `got serve`
and send a fresh share line. Advanced peer, discovery, and tracker overrides are documented in the
[publishing guide](../seeding.md).
