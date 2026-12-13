# Security Policy

Report vulnerabilities privately to `security@divmora.com` or via a private advisory at
[github.com/divmora/zenith-console/security/advisories/new](https://github.com/divmora/zenith-console/security/advisories/new).
We acknowledge within 48 hours and coordinate disclosure with you.

## Supported versions

Security fixes go into the latest minor release. Upgrade to it to get them; older releases are not patched.

## Operating the console safely

- **HTTPS**: run the console behind a TLS-terminating proxy and set `ZENITH_CONSOLE_PUBLIC_URL` to its `https://`
  address. Session cookies are marked `Secure` only when the public URL is `https://`.
- **Secrets**: set `ZENITH_CONSOLE_SECRET` (32+ random characters) and keep it, the OIDC client secret and any
  licence key out of git.
- **Sign-in**: list people explicitly in `ZENITH_CONSOLE_OIDC_ADMIN_EMAILS` / `_MEMBER_EMAILS`. Leave
  `ZENITH_CONSOLE_OIDC_REQUIRE_EMAIL_VERIFIED` on unless your provider verifies every address it sends.
- **Database**: TLS (`sslmode=require` or stricter) and a dedicated user. The database holds session hashes, the
  audit log and the licence key pasted in the UI.
- **The agent** runs code from the repositories it works on. From C1 the console runs it only in containers; see
  the security model in [docs/DESIGN.md](docs/DESIGN.md#4-security-model).
