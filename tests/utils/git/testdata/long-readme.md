# lantern

A small static-site generator that turns a folder of Markdown into a website,
without a configuration file you have to learn first.

> **Note:** lantern is a fixture. Nothing here is real software; the README is
> long on purpose, so a README view has to scroll, and it touches most of the
> Markdown a project README tends to use.

## Contents

1. [Why lantern](#why-lantern)
2. [Installation](#installation)
3. [Quick start](#quick-start)
4. [Project layout](#project-layout)
5. [Writing pages](#writing-pages)
6. [Templates](#templates)
7. [Configuration](#configuration)
8. [Command reference](#command-reference)
9. [Deployment](#deployment)
10. [Troubleshooting](#troubleshooting)
11. [FAQ](#faq)
12. [Contributing](#contributing)
13. [Changelog](#changelog)
14. [License](#license)

## Why lantern

Most site generators ask you to make a dozen decisions before the first page
appears. lantern makes those decisions for you and lets you change them later,
one at a time, when you actually have a reason to.

- **One binary.** No runtime, no package manager, no plugin registry.
- **Plain folders.** A page is a file; a section is a directory.
- **Fast rebuilds.** Only pages whose inputs changed are rendered again.
- **Readable output.** The generated HTML is indented and diffable.
- **No lock-in.** Your content stays ordinary Markdown with a little front
  matter, so moving to another tool later is a copy, not a migration.

What lantern deliberately does *not* do:

- It has no plugin system. If you need one, you have outgrown it.
- It does not bundle JavaScript or CSS. Put your assets in `static/` and they
  are copied as they are.
- It does not host anything. It writes files; serving them is up to you.

## Installation

### From a release

Download the archive for your platform, unpack it, and put the `lantern`
binary somewhere on your `PATH`:

```sh
tar -xzf lantern_linux_amd64.tar.gz
install -m 0755 lantern ~/.local/bin/lantern
lantern version
```

### From source

You need Go 1.27 or newer.

```sh
go install example.com/lantern/cmd/lantern@latest
```

### Checking the install

```console
$ lantern version
lantern 0.9.2 (linux/amd64)
```

## Quick start

Create a site, add a page, and preview it:

```sh
lantern new my-site
cd my-site
lantern page about "About me"
lantern serve
```

Then open <http://localhost:4000>. Edits to any file under `content/` show up
on the next reload; there is no need to restart `serve`.

When you are happy with it, build the final output:

```sh
lantern build
```

The site is written to `public/`, ready to upload.

## Project layout

A new site looks like this:

```text
my-site/
├── content/
│   ├── index.md
│   ├── about.md
│   └── posts/
│       ├── _section.md
│       └── 2026-01-04-hello.md
├── templates/
│   ├── base.html
│   ├── page.html
│   └── section.html
├── static/
│   ├── style.css
│   └── favicon.ico
└── lantern.toml
```

| Path         | What it holds                                   | Required |
|--------------|-------------------------------------------------|:--------:|
| `content/`   | Pages and sections, written in Markdown         |   yes    |
| `templates/` | HTML templates; defaults are used when missing  |    no    |
| `static/`    | Files copied verbatim into the output           |    no    |
| `lantern.toml` | Site-wide settings                            |    no    |
| `public/`    | Build output; safe to delete at any time        |    no    |

## Writing pages

Every page starts with optional front matter between `+++` lines, followed by
Markdown:

```markdown
+++
title = "Hello, world"
date = 2026-01-04
tags = ["intro", "meta"]
draft = false
+++

This is the first post. It has **bold**, *italic*, and `code`.
```

### Front matter fields

- `title` — the page title. Defaults to the file name.
- `date` — used for sorting and shown in lists. Defaults to the file's
  commit time, or its modification time outside a git repository.
- `tags` — a list of strings. Each tag gets a listing page.
- `draft` — when `true`, the page is built by `serve` but skipped by `build`.
- `weight` — an integer that overrides date ordering inside a section.

### Sections

A directory under `content/` is a section. Its `_section.md` file supplies the
section's own title and introduction, and the pages inside it are listed
beneath that, newest first.

### Links between pages

Link to another page by its path relative to `content/`:

```markdown
See the [about page](@/about.md) or the [first post](@/posts/2026-01-04-hello.md).
```

A link to a page that does not exist fails the build, so broken internal links
never reach the published site.

### Code blocks

Fenced code blocks are highlighted at build time:

```go
package main

import "fmt"

func main() {
	for i := range 3 {
		fmt.Println("hello", i)
	}
}
```

```python
def fib(n):
    a, b = 0, 1
    for _ in range(n):
        a, b = b, a + b
    return a
```

## Templates

Templates use Go's `html/template`. Each page is rendered with `page.html`,
each section with `section.html`, and both are wrapped by `base.html`.

The values available to a template:

| Name            | Type        | Meaning                              |
|-----------------|-------------|--------------------------------------|
| `.Title`        | string      | Page or section title                |
| `.Content`      | HTML        | Rendered Markdown body               |
| `.Date`         | time.Time   | Front-matter date                    |
| `.Tags`         | []string    | Front-matter tags                    |
| `.Pages`        | []Page      | Pages in a section (sections only)   |
| `.Site.Title`   | string      | `title` from `lantern.toml`          |
| `.Site.BaseURL` | string      | `base_url` from `lantern.toml`       |

A minimal `page.html`:

```html
{{ define "main" }}
<article>
  <h1>{{ .Title }}</h1>
  <time>{{ .Date.Format "2006-01-02" }}</time>
  {{ .Content }}
</article>
{{ end }}
```

## Configuration

Everything in `lantern.toml` is optional:

```toml
title = "My site"
base_url = "https://example.com/"
language = "en"

[build]
drafts = false
minify = true

[feed]
enabled = true
limit = 20
```

1. `title` and `base_url` are the two you will most likely set.
2. `build.minify` strips whitespace from the HTML output. Turn it off to make
   the output easier to read while you work on templates.
3. `feed.limit` caps how many entries the Atom feed holds.

## Command reference

### `lantern new <dir>`

Creates a new site in `<dir>` with the default templates and one example page.
Refuses to run if `<dir>` already exists and is not empty.

### `lantern page <path> [title]`

Creates a page at `content/<path>.md` with front matter filled in.

### `lantern serve`

Builds the site in memory and serves it on port 4000, rebuilding when files
change.

| Flag            | Default     | Description                     |
|-----------------|-------------|---------------------------------|
| `--port`        | `4000`      | Port to listen on               |
| `--bind`        | `127.0.0.1` | Address to listen on            |
| `--no-drafts`   | off         | Hide draft pages while serving  |

### `lantern build`

Writes the final site to `public/`.

| Flag            | Default     | Description                     |
|-----------------|-------------|---------------------------------|
| `--out`         | `public`    | Output directory                |
| `--clean`       | off         | Empty the output directory first |
| `--base-url`    | from config | Override `base_url`             |

### `lantern check`

Builds without writing anything and reports broken links, missing templates,
and front matter it does not understand. Exits non-zero if anything is wrong,
which makes it useful in CI.

## Deployment

lantern writes plain files, so any static host works. A few examples:

### rsync to a server

```sh
lantern build --clean
rsync -av --delete public/ me@example.com:/var/www/site/
```

### A CI job

```yaml
jobs:
  site:
    steps:
      - uses: actions/checkout@v4
      - run: lantern check
      - run: lantern build --clean
      - run: ./deploy.sh public/
```

---

## Troubleshooting

**`serve` shows an old version of a page.**
Your browser cached it. lantern sends `Cache-Control: no-store` while serving,
but some browsers ignore it for the first request; reload once more.

**The build fails with `unknown front matter key`.**
A front-matter key is misspelled. `lantern check` prints the file and line.

**Dates are wrong on every page.**
Outside a git repository, lantern falls back to file modification times, which
a fresh checkout or a copy resets. Set `date` in front matter for pages whose
date matters.

**Highlighting is missing from a code block.**
The fence needs a language name right after the backticks, and the name must
be one lantern knows. Unknown names are rendered as plain text, not as an
error.

## FAQ

### Can I use themes?

Not as a separate concept. A theme is just a `templates/` and `static/` folder;
copy one in.

### Does it support math?

No. Render math to SVG yourself and put it in `static/`.

### Why TOML and not YAML?

TOML has fewer surprises: no implicit types, no significant indentation, and
no `no` that turns into `false`.

### Is there a Windows build?

Yes. The release page has archives for Linux, macOS, and Windows on both
`amd64` and `arm64`.

## Contributing

Bug reports and small fixes are welcome. Before opening a larger change, please
open an issue to talk about it, so neither of us spends time on something that
will not be merged.

- Run `go test ./...` and `lantern check` against `testdata/site` before
  sending a change.
- Keep commits focused; one change per commit.
- New behaviour needs a test.

- [x] Incremental rebuilds
- [x] Atom feed
- [ ] Sitemap generation
- [ ] Image resizing

## Changelog

### 0.9.2

- Fixed `serve` missing changes to files in newly created directories.
- `check` now reports links to draft pages.

### 0.9.1

- `build --clean` no longer deletes the output directory itself, only its
  contents, so a mounted directory keeps working.

### 0.9.0

- Added `weight` to front matter.
- Added the `check` command.
- **Breaking:** `config.toml` was renamed to `lantern.toml`.

### 0.8.0

- First public release.

## License

lantern is released under the MIT License. See `LICENSE` for the full text.
