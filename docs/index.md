---
layout: splash
title: Get started
hero:
  title: pfly-cli
  tagline: Edit your website on your computer, share a preview for feedback, and publish when you’re ready.
  image:
    src: /assets/paper-dragon.svg
    alt: A folded paper dragon in flight
    width: 520
    height: 385
  actions:
    - text: Usage guide
      link: /usage.html
    - text: GitHub
      link: https://github.com/reidransom/pfly-cli
      variant: secondary
---

## Install pfly

{% capture shell %}
```sh
curl -fsSL https://raw.githubusercontent.com/reidransom/pfly-cli/main/install.sh | sh
```

On macOS and Linux, the script installs `pfly` in `~/.local/bin`.
The first time you run `pfly open`, it prepares Mise, Git, and `git-credential-r2ware`.
On [Linux arm64]({{ '/usage.html#git-on-linux-arm64' | relative_url }}), install Git from your distribution if it's missing.
{% endcapture %}
{% capture homebrew %}
```sh
brew install reidransom/tap/pfly
```

For macOS and Linux via the [Homebrew tap](https://github.com/reidransom/homebrew-tap).
{% endcapture %}
{% capture mise %}
```sh
mise use -g github:reidransom/pfly-cli
mise exec -- pfly --version
```

To select a specific [release](https://github.com/reidransom/pfly-cli/releases), append its version to the package name, for example `github:reidransom/pfly-cli@0.2.1`.
{% endcapture %}
{% capture go %}
```sh
go install github.com/reidransom/pfly-cli/cmd/pfly@latest
```

Build from source with Go 1.24 or newer.
{% endcapture %}
{% capture methods %}
{% include components/tab.html label="Install script" content=shell %}
{% include components/tab.html label="Homebrew" content=homebrew %}
{% include components/tab.html label="Mise" content=mise %}
{% include components/tab.html label="Go" content=go %}
{% endcapture %}
{% include components/tabs.html content=methods %}

## From preview to publication

pFly works with the version in your website folder. Ask your [agent]({{ '/usage.html#ai-agents' | relative_url }}) to change versions for you. Opening, editing or switching versions never updates a hosted page.

{% include components/link-card.html title="Local Preview" description="Open an existing website or initialize an empty one with a homepage and a separate Coming Soon version." href="/usage.html#open-your-website" %}
{% include components/link-card.html title="Shared Preview" description="Run pfly share --name client to send a review link. Reuse the name to update that link from any version." href="/usage.html#share-a-preview" %}
{% include components/link-card.html title="Live Website" description="Run pfly publish to review exactly what visitors will see and confirm the update in pFly." href="/usage.html#publish-your-website" %}
