const links = Array.from(document.querySelectorAll(".contents a"));
const headings = links.map(link => document.getElementById(link.hash.slice(1)));

if (links.length) {
  function highlightSection() {
    const end = window.scrollY + window.innerHeight >= document.body.scrollHeight - 1;
    const current = end ? headings.length - 1 : headings.findLastIndex(heading =>
      heading && heading.getBoundingClientRect().top <= 80
    );
    const active = links[Math.max(0, current)];
    if (active.hasAttribute("aria-current")) return;
    for (const link of links) link.removeAttribute("aria-current");
    active.setAttribute("aria-current", "location");
  }

  highlightSection();
  window.addEventListener("scroll", highlightSection, { passive: true });
  window.addEventListener("resize", highlightSection);
}

if (navigator.clipboard) {
  for (const code of document.querySelectorAll("pre > code")) {
    const button = document.createElement("button");
    button.type = "button";
    button.textContent = "Copy";
    button.setAttribute("aria-live", "polite");
    button.addEventListener("click", async () => {
      try {
        await navigator.clipboard.writeText(code.textContent.trim());
        button.textContent = "Copied";
      } catch {
        window.getSelection().selectAllChildren(code);
        button.textContent = "Selected";
      }
      setTimeout(() => button.textContent = "Copy", 1800);
    });
    code.parentElement.append(button);
  }
}

for (const box of document.querySelectorAll("[data-install-tabs]")) {
  const tabs = Array.from(box.querySelectorAll('[role="tab"]'));
  function activate(tab, focusTab) {
    for (const t of tabs) {
      const selected = t === tab;
      t.setAttribute("aria-selected", selected ? "true" : "false");
      t.tabIndex = selected ? 0 : -1;
      const panel = document.getElementById(t.getAttribute("aria-controls"));
      if (panel) panel.hidden = !selected;
    }
    if (focusTab) tab.focus();
  }
  for (const tab of tabs) {
    tab.addEventListener("click", () => activate(tab, false));
    tab.addEventListener("keydown", event => {
      const i = tabs.indexOf(tab);
      if (event.key === "ArrowRight") activate(tabs[(i + 1) % tabs.length], true);
      else if (event.key === "ArrowLeft") activate(tabs[(i - 1 + tabs.length) % tabs.length], true);
      else if (event.key === "Home") activate(tabs[0], true);
      else if (event.key === "End") activate(tabs[tabs.length - 1], true);
      else return;
      event.preventDefault();
    });
  }
}
