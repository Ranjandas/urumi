<div align="center">

<img src="web/public/favicon.svg" width="112" height="112" alt="The Urumi logo: a coiled sword in the shape of the Malayalam letter ഉ">

# Urumi

**Practice is your edge.**

Hands-on scenarios in real labs, on your own computer.

[Documentation](https://urumi.dev/docs/) · [Install](https://urumi.dev/get-started/install/) · [Take your first scenario](https://urumi.dev/get-started/first-scenario/) · [Write a pack](https://urumi.dev/write-packs/first-pack/)

<br>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/src/assets/screenshots/workbench-dark.png">
  <img src="docs/src/assets/screenshots/workbench-solved.png" width="860" alt="The Urumi workbench during a scenario. The question is on the left, the Lab Brief is at the top right, and a terminal is at the bottom right.">
</picture>

</div>

Urumi builds a lab, starts the clock and checks what you did. You work in a real terminal, and solve each task your own way. It is one program with a web interface, and you don't need an account.

- **Real labs.** Containers, scripts on your computer, or machines built with OpenTofu and Terraform.
- **Strict or practice.** Work against the clock, or check each answer as you go and open hints.
- **Reports that explain.** See what each check ran, what it expected and what it found. Export to PDF, JSON or Markdown.
- **Yours.** Urumi runs on your computer, and your answers and reports stay there.
- **Open format.** A scenario is a folder you can read, change and share with Git.

## Try it

> [!NOTE]
> Urumi is in preview: the format may change before 1.0. Homebrew and the install script below both install the newest preview.

Install it with Homebrew:

```sh
brew install Ranjandas/tap/urumi
```

Or, on Linux or macOS, with the install script:

```sh
curl -fsSL https://urumi.dev/install.sh | sh
```

On Windows, in PowerShell (a preview):

```powershell
irm https://urumi.dev/install.ps1 | iex
```

Then add a scenario and start Urumi:

```sh
urumi pack add https://github.com/Ranjandas/urumi.git --subpath packs/linux-ops-mini
urumi ui
```

These scenarios come with Urumi:

| Scenario | What you do | Time | Needs |
| --- | --- | --- | --- |
| `linux-ops-mini` | Share a folder safely, bring a broken website back, read a log and schedule a backup | 30 min | Docker |
| `kubernetes-ops-mini` | Deploy an app to a real cluster, repair a broken one, pass it settings and limit access | 40 min | Docker |
| `iac-aws-mini` | Describe AWS as code on a local emulator: shape data, build a network, refactor safely and share state | 60 min | Docker |
| `smoke-local` | Two short tasks that show how Urumi works | 15 min | Nothing else |

Next, [take your first scenario](https://urumi.dev/get-started/first-scenario/). There are more ways to install in [Install Urumi](https://urumi.dev/get-started/install/).

## Supported and preview

| | Supported | Preview |
| --- | --- | --- |
| System | macOS, Linux, and Linux inside WSL | The Windows build |
| Driver | `exec`, `docker-compose` | `terraform`, SSH targets, `kind`, `minikube` and other plugins |

CI runs the full Go test suite on Linux and macOS (with all sample scenarios on Linux and an `exec` scenario end-to-end on macOS). On Windows (preview), CI builds all packages and runs the supervisor, terminal, sandbox, and install-script tests; it does not run Docker, SSH, or full pack tests beyond the release smoke test. Preview parts may have gaps, and may change.

## Write your own scenarios

A pack is a folder with an `urumi.yaml`, your questions and a way to build the lab: shell scripts, Docker Compose or OpenTofu and Terraform. Start with [Write your first pack](https://urumi.dev/write-packs/first-pack/).

## Why the name?

An [urumi](https://en.wikipedia.org/wiki/Urumi) is the flexible sword of Kalaripayattu, the martial art of Kerala. It is usually the last weapon a student is taught, because it can hurt the person who holds it. [Read the story](https://urumi.dev/story/).

## What is in this repository

| Folder | What it holds |
| --- | --- |
| `cmd/`, `internal/`, `pkg/` | The Go program, and the `kind` and `minikube` driver plugins |
| `web/` | The web interface |
| `docs/` | The documentation site. [`docs/examples`](docs/examples) holds the packs the guide uses, and [`docs/design`](docs/design) the architecture notes. |
| `packs/` | Sample packs |
| `skills/urumi-pack-author/` | An agent skill for writing packs |
| `packages/tokens/` | Colours and fonts shared by the app and the site |
| `packages/story/` | The story behind the name, shown in the app and on the site |

To build from source you need Go, Node.js and pnpm:

```sh
make build-full
./bin/urumi version
```

To work on the documentation:

```sh
pnpm install
pnpm --filter docs dev
```

See [CONTRIBUTING.md](CONTRIBUTING.md) for tests, and [SECURITY.md](SECURITY.md) to report a security problem and to see what Urumi protects.

## Licence

Urumi is licensed under the [Apache License 2.0](LICENSE). The sample scenarios in `packs/` are under the same licence. The starter pack the pack-author skill copies is under [MIT-0](https://opensource.org/license/mit-0), so you can use it for your own scenarios without credit.

Urumi is not affiliated with any certification vendor. Scenarios come from their authors, who follow the [content rules](https://urumi.dev/write-packs/content-rules/), which also say how to report a scenario that breaks them.

## Name and logo

The licence covers the code, not the name. You may say that your work uses or is based on Urumi. Please don't call a fork or a product "Urumi", or use the Urumi logo for it, in a way that suggests it is this project.
