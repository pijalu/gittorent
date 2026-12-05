// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later
// Copy only recorded argv text. Decorative prompts and captured output never enter the clipboard.
(() => {
  "use strict";

  async function copyText(text) {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text);
      return;
    }
    const scratch = document.createElement("textarea");
    scratch.value = text;
    scratch.setAttribute("readonly", "");
    scratch.style.position = "fixed";
    scratch.style.opacity = "0";
    document.body.appendChild(scratch);
    scratch.select();
    const copied = document.execCommand("copy");
    scratch.remove();
    if (!copied) throw new Error("copy command was refused");
  }

  document.querySelectorAll("[data-terminal-copy]").forEach((button) => {
    button.addEventListener("click", async () => {
      const terminal = button.closest(".terminal");
      const status = terminal.querySelector(".terminal-copy-status");
      const commands = terminal.querySelectorAll(".terminal-command-text");
      const command = Array.from(commands, (line) => line.textContent).join("\n");
      try {
        await copyText(command);
        button.textContent = "Copied";
        status.textContent = "Command copied without prompt or output.";
      } catch {
        button.textContent = "Copy failed";
        status.textContent = "Clipboard unavailable; focus the terminal and select the command.";
      }
      window.setTimeout(() => { button.textContent = "Copy command"; }, 2000);
    });
  });
})();
