# Security Policy

## Reporting a Vulnerability

If you discover a security issue (for example, DNS/traffic leak, unintended credential exposure, privilege escalation in macOS/Windows helpers, or unsafe config rendering), please **do not** open a public issue with exploit details or sensitive logs.

Instead, report it privately via GitHub Security Advisories on this repository:
https://github.com/Liwen1234-cyber/orbit/security/advisories/new

Please include:
- Orbit version and OS (macOS / Windows version).
- Steps to reproduce.
- Relevant sanitized logs (remove subscription URLs, tokens, UUIDs, private keys, and personal IP addresses).

## Credential Hygiene

- Orbit never bundles WARP accounts or subscription credentials in release artifacts.
- Do not attach `warpscout-account.json`, `subscription-cache.json`, `vpngate-*.json`, or raw subscription URLs to public issues or pull requests.
