# Security Policy

## Supported versions

Security fixes are provided for the latest release. Older versions may not receive
backports; upgrade to the latest release before reporting a problem when possible.

## Reporting a vulnerability

Please do not open a public GitHub issue for security vulnerabilities.

Send a private report to the maintainers with:

- affected version (`aerotunnel-server -version` / `aerotunnel-client -version`);
- operating system and architecture;
- a short description and reproduction steps;
- relevant logs with PSK, tokens, passwords, wallet addresses, and public IPs removed.

Please allow reasonable time for a fix before public disclosure. We will acknowledge
the report and coordinate a release when a fix is ready.

## Secrets in issues and pull requests

Never paste any of the following into a GitHub issue, pull request, screenshot, or log:

- PSK / pre-shared keys;
- access tokens (`AT1.xxx`) or API keys (`atk_...`);
- panel passwords or SSH credentials;
- private keys or certificate private keys;
- real wallet addresses if they should remain private.

Use placeholders such as `AT1.REDACTED`, `192.0.2.10`, and `example.com`.
