# Contributing

Thanks for improving AeroTunnel.

## Development rules

- Go 1.24+, standard library only. Do not add third-party Go dependencies.
- Frontend is plain HTML/CSS/JS embedded under `internal/web`; no frameworks or CDNs.
- Keep `data/`, PSKs, tokens, certificates, and real server addresses out of commits.
- Preserve backward compatibility for configuration and wire formats.
- Changes to fee scheduling, job mapping, protocol framing, or Mux health logic
  require regression tests.

## Local verification

From the repository root:

```powershell
# Windows PowerShell
node scripts/verify.js
```

```bash
# Linux / macOS
node scripts/verify.js
```

The verification runs frontend syntax checks, formatting, `go vet`, tests, and build.
A pull request should not be merged while this command is red.

## Pull requests

- Keep changes focused; describe behavior, files, and verification in the PR.
- Include tests for behavior changes.
- Do not include generated binaries, release zips, runtime data, or secrets.
- By contributing, you agree that your contribution is licensed under the project's
  `LICENSE` and may be included in official releases.

## Security

See [SECURITY.md](SECURITY.md). Do not open public issues for vulnerabilities.
