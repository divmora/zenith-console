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
  socket, controls the host. Run it on a dedicated host or VM, or point `DOCKER_HOST` at a separate daemon. The
  Kubernetes executor needs no socket: only pods and pods/exec in its sandbox namespace
  (`deploy/kubernetes/sandboxes.yaml`); keep that namespace for sandboxes alone.
- **The agent** runs code from the repositories it works on, in a container per task: no code host token (only the
  clone step has it), all capabilities dropped, no-new-privileges, CPU, memory and process limits. It has network
  access: with the `egress` licence feature, `ZENITH_CONSOLE_SANDBOX_EGRESS_ALLOW` limits it to the hosts you list.
  Code in the sandbox can still send data to those hosts, so keep the list short. The model key of the task's profile is in the sandbox for zenith; zenith gives the agent's commands a cleaned
  environment without it and makes its own process unreadable through `/proc`, but code running in the sandbox is
  untrusted: give model keys the least access you can (for example a Bedrock-only IAM role with short-lived keys, or a
  gateway key with a spending limit) and set budgets.
- **Repository secrets** (`ZENITH_REPO_SECRET_<NAME>`): named, never stored. The setup script runs code from the repository and its
  dependencies, so it can leak what it gets; an agent that is given one can too. Use read-only, short-lived tokens. The
  console hides the values, also encoded as base64 or in a URL, in what it stores and shows, except in plan checkpoints; code that wants
  to can still disguise them.
- **Sandbox images** that admins allow run the clone and the publish step, which have the code host token: allow only
  images you build or trust, best by digest.
- **Kept environments** (Docker volumes `zc-cache-*`, or the Kubernetes claim) hold what setup scripts left in the
  repository and the home directory, credentials files included. Only tasks on the default branch write them.
- **Code host tokens**: the console reads them from its environment by name and never stores them. They need write
  access to open pull requests. Only the clone containers and the publish step (`zenith publish`, in its own sandbox,
  after the agent has finished) get them; the agent's sandbox never does. Consider a token per console limited to the
  repositories you allow.
- **Plan checkpoints** hold the agent's conversation while a plan waits for review (tool outputs included), in the
  database. zenith redacts the secrets it recognises in results and events; treat the database as holding code.
- **Webhooks** (`POST /webhooks/{host}`) need no sign-in: GitHub deliveries must carry a valid
  `X-Hub-Signature-256`, GitLab ones the secret token. Deliveries are remembered for a week, so a replay starts
  nothing. Only allowed repositories, and only people with write access (comments) start tasks.
- **Issue text is untrusted input to the agent.** It runs in the same sandbox as any task, without the host token; the
  console's comments back to the issue neutralise mentions and GitLab quick actions in the agent's text.
- **Model keys** are named, never stored: a profile's `api_key_env` must be a provider's own key variable or
  `ZENITH_MODEL_KEY_<NAME>`, so no other console secret (OIDC, code host token) can be sent to a model endpoint.
