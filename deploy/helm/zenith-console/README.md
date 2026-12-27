# zenith-console Helm chart

Installs [Zenith Console](https://github.com/divmora/zenith-console) on Kubernetes. Each task step runs in its own pod
from the `zenith` image; the chart creates the permissions the console needs for that.

> **Licence.** Running tasks in pods needs a Divmora licence with the `kubernetes` feature (trial and enterprise plans
> have it). Without one the console starts and people can sign in, but tasks fail. The free core runs tasks through
> Docker: use [Docker Compose](https://github.com/divmora/zenith-console#quick-start-docker-compose) for that.

The chart is published with every release as an OCI artifact. Its version is the console version, and it pins that
release's image by digest.

```bash
helm install zenith-console oci://ghcr.io/divmora/charts/zenith-console \
  --namespace zenith-console --create-namespace -f values.yaml
```

## Minimal values

```yaml
console:
  publicUrl: https://zenith.example.com
oidc:
  issuer: https://accounts.google.com
  adminEmails: [admin@example.com]
secret:
  databaseUrl: postgres://console:...@db.example.com:5432/console?sslmode=require
  oidcClientId: "..."
  oidcClientSecret: "..."
  secret: "<openssl rand -hex 32>"
  license: "DIV1..."
  extra:
    GITHUB_TOKEN: "..."
    ANTHROPIC_API_KEY: "..."
sandboxes:
  namespace: zenith-sandboxes
  createNamespace: true
ingress:
  enabled: true
  className: nginx
  tls: [{ secretName: zenith-tls, hosts: [zenith.example.com] }]
```

Register `<publicUrl>/auth/callback` as a redirect URI with the identity provider. Then sign in and add code hosts,
repositories and model profiles in the console; they name the variables in `secret.extra` that hold their tokens and
keys. To try the chart without a database of your own, set `postgresql.enabled: true` and leave out `databaseUrl`.

## Good to know

- **Upgrades and restarts end running tasks** with the error "the console stopped while the task ran". Changing the
  chart's Secret restarts the console too.
- **Several replicas** share the queue through the database. Put the licence key in the Secret then: a key pasted on the
  Licence page reaches only the replica that received it until the others restart.
- **Sandboxes get open egress by default** so that the agent can clone, call the model and download packages. That
  includes your private network and the cloud metadata endpoint. `sandboxes.networkPolicy.restrictEgress: true` allows
  only DNS and HTTPS to public addresses; add private hosts under `extraEgress`. If your pods, nodes or private
  services have public IPv6 addresses, as on AWS, add your network's IPv6 ranges to `blockedIpv6Cidrs` (setting it
  replaces the defaults, so keep those too). Network policies need a network plugin that enforces them.
- **Egress allowlist** (needs the `egress` licence feature): `sandboxes.egressAllow: [github.com, api.github.com,
  api.anthropic.com]` limits sandboxes to those hosts, by name. The console starts a small proxy pod next to each
  sandbox, and the chart's network policy lets sandboxes connect to nothing else, DNS included. Before each task the
  console checks that this holds, and fails the task when the network plugin doesn't enforce it. `restrictEgress`
  then applies to the proxies: a private host needs both `egressAllow` and `extraEgress`. Kubernetes always lets a
  pod reach its own node. See [the console's README](https://github.com/divmora/zenith-console#egress-allowlist-paid).
- **Setup scripts** of repositories run again for every task unless `sandboxes.cache.existingClaim` names a
  PersistentVolumeClaim to keep their work in. Create it in the sandboxes' namespace, `ReadWriteMany` when sandboxes run on
  several nodes. Secrets for the scripts go in `secret.extra` as `ZENITH_REPO_SECRET_<NAME>`. A removed repository's folder stays in
  the claim until you delete it. See [the console's README](https://github.com/divmora/zenith-console#repository-environments).
- **With your own Secret** (`secret.existingSecret`), restart the console after changing it
  (`kubectl rollout restart`).

## Values

| Key | Default | |
|---|---|---|
| `image.repository`, `image.tag`, `image.digest` | `ghcr.io/divmora/zenith-console`, appVersion | console image; a digest wins over the tag |
| `replicaCount` | `1` | more than one needs `secret.secret` |
| `console.publicUrl` | | **required**: the URL people open, with no path |
| `console.sessionTTL`, `console.triggerLabel` | `12h`, `zenith` | session length; the issue label that starts a task |
| `console.env` | `{}` | any other startup variable, not secret |
| `oidc.issuer` | | **required** |
| `oidc.adminEmails`, `memberEmails` | `[]` | who signs in; at least one rule is **required** |
| `oidc.approverEmails`, `adminGroups`, `approverGroups`, `memberGroups`, `memberDomains` | `[]` | need the `sso_rules` licence feature |
| `oidc.scopes`, `groupsClaim`, `requireEmailVerified` | | as `ZENITH_CONSOLE_OIDC_*` |
| `smtp.address`, `from`, `username`, `tls` | | mail server (`host:port`) for people's notifications; `tls` is `starttls`, `tls` or `none` |
| `secret.create`, `secret.existingSecret` | `true`, | use your own Secret; its keys are the variable names (`ZENITH_CONSOLE_DATABASE_URL`, `ZENITH_CONSOLE_OIDC_CLIENT_ID`, `ZENITH_CONSOLE_OIDC_CLIENT_SECRET`, `ZENITH_CONSOLE_SECRET`, `ZENITH_CONSOLE_LICENSE_KEY`, ...) |
| `secret.databaseUrl` | | **required** unless `postgresql.enabled` |
| `secret.oidcClientId`, `secret.oidcClientSecret` | | the ID is **required** |
| `secret.secret` | | 32+ characters, signs the sign-in cookie |
| `secret.license`, `secret.metricsToken` | | licence key; bearer token for `/metrics` (16+ characters) |
| `secret.smtpPassword` | | password for `smtp.username` |
| `secret.extra` | `{}` | code host tokens, webhook secrets, model API keys, notification channels' addresses (`ZENITH_NOTIFY_<NAME>`) |
| `serviceAccount.*`, `rbac.create` | `true` | the console's account and its Role in the sandboxes' namespace |
| `sandboxes.image` | the release's own | zenith image tasks run in |
| `sandboxes.namespace`, `sandboxes.createNamespace` | release namespace, `false` | where sandboxes run; a namespace of their own is recommended |
| `sandboxes.serviceAccount.*` | created | account of sandbox pods: no permissions, no token; carries `imagePullSecrets` |
| `sandboxes.cpu`, `memory`, `ephemeralStorage`, `nodeSelector` | `2`, `4g`, `10Gi`, `{}` | per sandbox |
| `sandboxes.tolerations` | `[]` | for sandbox pods, to run them on tainted nodes. The top-level `tolerations` are the console's own |
| `sandboxes.taskTimeout`, `maxConcurrency`, `passEnv` | `1h`, `0`, `[]` | |
| `sandboxes.cloneDepth` | `50` | commits of history each sandbox clones; `0` clones all of it |
| `sandboxes.cache.existingClaim` | `""` | a claim in the sandboxes' namespace that keeps what setup scripts prepared |
| `sandboxes.egressAllow` | `[]` | the only hosts sandboxes may reach; needs the `egress` licence feature |
| `sandboxes.networkPolicy.*` | no ingress | `restrictEgress`, `blockedCidrs` (IPv4), `blockedIpv6Cidrs`, `extraEgress` |
| `service.*`, `ingress.*` | ClusterIP :80, off | `ingress.host` defaults to the host of `console.publicUrl` |
| `resources`, `podSecurityContext`, `securityContext`, scheduling, `extraEnv`, `extraVolumes`, probes | | read-only root filesystem, non-root |
| `podDisruptionBudget.*`, `serviceMonitor.*` | off | the ServiceMonitor uses `secret.metricsToken` |
| `postgresql.*` | off | a single PostgreSQL pod for trials (no backups); password generated and kept |
| `tests.enabled` | `true` | `helm test` checks `/readyz` through the Service |

`values.schema.json` validates every value. `make helm-lint` lints and renders the chart with each file in `ci/`.
