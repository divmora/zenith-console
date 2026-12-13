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
- **Docker socket**: the console starts sandboxes through the Docker daemon. Whoever controls the console, or its
  socket, controls the host. Run it on a dedicated host or VM, or point `DOCKER_HOST` at a separate daemon.
- **The agent** runs code from the repositories it works on, in a container per task: no code host token (only the
  clone step has it), all capabilities dropped, no-new-privileges, CPU, memory and process limits. It has network
  access, and until the model proxy arrives (C4) it can read the model credentials in `ZENITH_CONSOLE_SANDBOX_PASS_ENV`:
  give those the least access you can (for example a Bedrock-only IAM role with short-lived keys).
- **Code host tokens**: read access is enough until publishing arrives (C2). The console reads them from its
  environment by name and never stores them.
