# Contributing

Thank you for considering contributing to axon! Please follow these guidelines to keep the codebase consistent and maintainable.

## Getting started

### Prerequisites
- Go 1.26.2 or later
- Git

### Setup
```sh
git clone https://github.com/atakang7/axon
cd axon
scripts/each.sh build ./...  # verify it compiles
```

Run `scripts/each.sh test -race ./...`, or `go test ./...` inside one piece. Tests run against real files and real processes in `t.TempDir()`, never mocks of our own code, and never touch the network — the turn loop is exercised against a scripted `Model`. New behaviour changes land with tests.

## Philosophy

Before changing how the parts fit together, read [the Axon puzzle](docs/design/puzzle/README.md):
where Axon is going, why, and which piece is next.

**Minimalism is paramount.** axon is intentionally small and focused. Before adding anything, ask:
- Is this truly essential to the core experience?
- Could this be done by the user (or the agent) instead of being built‑in?
- Is it a *runtime* concern, or a product decision? Anything that costs tokens on every call belongs to the embedder.

**No unnecessary abstractions.** Prefer concrete, straightforward code. If you find yourself creating interfaces or factories, reconsider.

**Self‑documenting code.** Comments are for *why*, not *what*. The code should speak for itself.

## Guidelines

### Code style
- Follow standard Go conventions (gofmt, go vet, goimports)
- Use short, descriptive names
- Functions should do one thing
- Keep functions under 50 lines when possible
- Export only what's needed

### Testing
- Every change that touches logic should have a test
- Tests should be fast and isolated; use `t.TempDir()` and `t.Setenv`
- Use table‑driven tests for similar cases
- Prefer real execution over mocks: real files, real processes, real `rg`. Fake only what crosses the network — implement `axon.Model` for that
- When a test covers a bug fix, verify it fails without the fix before you submit it
- Run `scripts/each.sh vet ./... && scripts/each.sh test -race ./...` before submitting

### Pull requests
- **One feature/fix per PR** – keep changes focused
- **Descriptive title** – what changed, not "Update foo"
- **Clear description** – what problem it solves, how it works
- **Reference issues** – link to related issues
- **Update documentation** – if behavior changes, update README or comments

### Commit messages

axon uses [Conventional Commits 1.0.0](https://www.conventionalcommits.org/en/v1.0.0/). Every commit on `main` must follow the format — a CI job (`commitlint`) enforces this on pull requests.

**Format**

```
<type>(<optional scope>): <short imperative subject>

<optional body explaining why, wrapped at ~72 cols>

<optional footer(s), including BREAKING CHANGE>
```

**Allowed types**

| Type       | Purpose                                              |
| ---------- | ---------------------------------------------------- |
| `feat`     | New user-facing feature or public-API addition       |
| `fix`      | Bug fix                                              |
| `perf`     | Performance improvement with no behavior change      |
| `refactor` | Internal restructure, no behavior change             |
| `docs`     | Documentation only                                   |
| `build`    | Build system, `go.mod`, release tooling              |
| `test`     | Adding or fixing tests                               |
| `ci`       | CI configuration                                     |
| `chore`    | Maintenance not covered above                        |
| `style`    | Formatting, whitespace, no code change               |
| `revert`   | Reverts a previous commit                            |

Mark **breaking changes** either with `!` after the type (`feat!: drop NewBare constructor`) or with a `BREAKING CHANGE:` footer:

```
feat: collapse Handler interface into Config.OnEvent

BREAKING CHANGE: agent.Handler, HandlerFunc, MultiHandler are removed.
Set Config.OnEvent to a closure instead.
```

**Examples**

```
feat(agent): add SessionPath helper on *Agent
fix(exec): cancel background shell on Interrupt
perf(pruner): skip token count when last fire still fresh
docs: align README minimum embed with required SystemPrompt
refactor(memory): move Park/Forget out of tool surface
ci: enforce conventional commits on PRs
chore: bump setup-go action to v5
```

Subjects are lowercase, imperative ("add", not "added" or "adds"), and ≤ 100 chars.

## Development workflow

1. **Fork** the repository
2. **Create a branch** from `main`
3. **Make your changes** (with tests where applicable)
4. **Verify** with `scripts/each.sh build ./...`
5. **Update documentation** if behavior or surface changes
6. **Push** to your fork
7. **Open a pull request**

## Project structure

Axon is one repository with many parts: the runtime, the agents made from it, the
windows to talk to them, and the daemon between machines. Each part is one folder.
[Architecture](docs/src/content/docs/internals/architecture.md) says what each one
is and what it may use, and `e2e/parts_test.go` checks it.

Two questions tell where new code goes:

- **Can you close it while the agent keeps working?** Then it is a window, and no
  other part may depend on it.
- **Would an agent that never writes code need it?** If not, it doesn't belong in
  `runtime/`.

`cmd/` only puts parts together.

- **One concern per file**: `tool_call.go` runs a tool, `client_stream.go` reads the reply, `context_limits.go` decides how much fits. A file that needs "and" in its description is two files.
- **Functions split by intent**: a long flat `switch` over event kinds is fine; a function that does four things in a row is four functions.
- **Few dependencies**: the runtime uses the standard library, a YAML reader and `golang.org/x/sys`. Keep it that way.

## Releases

`scripts/ship.sh` releases HEAD: it vets, takes the next patch tag, builds the binaries for every platform and the VS Code extension, and publishes one GitHub Release. `FULL_TESTS=1` runs the whole suite first. The manual `Release Axon Binaries` workflow does the same for a tag that has no release yet.

## Questions?

- Check existing issues and PRs first
- Open an issue for bugs or feature requests
- Keep discussions focused and constructive
