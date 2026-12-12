const links = Array.from(document.querySelectorAll(".contents a"));
const headings = links.map(link => document.getElementById(link.hash.slice(1)));

function highlightSection() {
  const end = window.scrollY + window.innerHeight >= document.body.scrollHeight - 1;
  const current = end ? headings.length - 1 : headings.findLastIndex(heading =>
    heading.getBoundingClientRect().top <= 80
  );
  const active = links[Math.max(0, current)];
  if (active.hasAttribute("aria-current")) return;
  for (const link of links) link.removeAttribute("aria-current");
  active.setAttribute("aria-current", "location");
}

highlightSection();
window.addEventListener("scroll", highlightSection, { passive: true });
window.addEventListener("resize", highlightSection);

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
