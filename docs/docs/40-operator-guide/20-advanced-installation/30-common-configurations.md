---
sidebar_label: Common Configurations
---

# Common Configurations

This document outlines common advanced installation scenarios and
configurations for Kargo. 

:::info

For complete parameter documentation, refer to the
[chart documentation](https://github.com/akuity/kargo/blob/main/charts/kargo/README.md).

:::

:::info

For more information on how to apply these configurations, see the
advanced installation guides for [Helm](10-advanced-with-helm.md) and
[Argo CD](20-advanced-with-argocd.md).

:::

## Standard Kubernetes Configuration

For common Kubernetes configurations, like setting a `nodeSelector`, `labels`,
`annotations`, `affinity`, `tolerations`, etc. Kargo supports both global and
resource-specific configurations. For example, to add `labels` to all resources
created by Kargo, the following configuration can be used:

```yaml
global:
  labels:
    label.example.com/key: value
```

To add `labels` to a specific component (the `kargo-controller` in this example),
the following configuration can be used:
    
```yaml
controller:
  labels:
    label.example.com/key: value
```

:::note

For a full list of supported configurations, refer to the
[Global Parameters](https://github.com/akuity/kargo/blob/main/charts/kargo/README.md#global-parameters)
or the component-specific parameter sections in the chart documentation.

:::

## API Configuration

Kargo supports a number of API-related configurations that can be set at
installation time. These configurations are used to control the behavior of
Kargo's API server and its web-based user interface.

:::info

The sections below outline common configurations for the API server. For a full
list of supported configurations, refer to the
[API Parameters](https://github.com/akuity/kargo/blob/main/charts/kargo/README.md#api).
section in the chart documentation.

:::

### API Host

By default, the API server host (i.e. the domain or IP address that the API is
accessible at) is set to `localhost`. This host is used for generation of
`Ingress` resources, certificates, the OpenID Connect issuer and callback URLs,
and any URLs that are exposed to users.

To configure the API host, set the following configuration:

```yaml
api:
  host: kargo.example.com
```

:::note

The host is allowed to include a port number, e.g. `kargo.example.com:8080`,
but should not include a protocol (e.g. `http://` or `https://`) as this is
automatically inferred from other configuration options.

:::

### API Service

By default, Kargo will create a `Service` resource for the API server with the
type `ClusterIP`, which is only accessible within the cluster or through
[port forwarding](https://kubernetes.io/docs/tasks/access-application-cluster/port-forward-access-application-cluster/).

:::caution

Changing the API server service type can expose the API server to the internet
in an insecure manner. Refer to the
[Secure Configuration](../40-security/10-secure-configuration.md) section for
more information on securing the API server.

:::

:::info

Instead of making use of a `Service` resource, you can also expose the API
server using an [`Ingress` resource](#api-ingress).

:::

If you want to expose the API server to the internet, but do not want to make
use of an `Ingress` resource, you can change the service type:

```yaml
api:
  service:
    type: LoadBalancer
```

In addition, when using a `LoadBalancer` or `NodePort` service type, you can
configure the service to use a specific port:

```yaml
api:
  service:
    type: LoadBalancer
    port: 443
```

### API TLS

By default, Kargo enables TLS directly on the API server, using a certificate
that [cert-manager](https://cert-manager.io/) issues from a CA it creates for
the chart. Clients will not trust that CA unless configured to.

:::note

With the default configuration, cert-manager must be installed in the cluster.

:::

To have cert-manager issue the certificate from an issuer of your choosing,
reference that issuer in the same form as a cert-manager `Certificate`'s
`spec.issuerRef`. The certificate names only the API server's public host, so
an ACME issuer, such as one backed by Let's Encrypt, works here:

```yaml
api:
  tls:
    certManager:
      issuerRef:
        name: letsencrypt
        kind: ClusterIssuer
```

To supply your own certificate instead, name an existing
[TLS `Secret`](https://kubernetes.io/docs/concepts/configuration/secret/#tls-secrets)
in the same namespace as the API server. The chart then creates no certificate
for the API server.

```yaml
api:
  tls:
    existingSecret: my-api-cert
```

#### Internal TLS

Kargo's components inside the cluster, such as the controller, reach the API
server on a separate, internal port, through the `kargo-api-internal` `Service`,
which is never exposed outside the cluster. That port has its own TLS settings,
under `api.internal.tls`, which are independent of `api.tls`. By default, its
certificate comes from the same CA that cert-manager creates for the chart, and
the controller trusts it automatically.

The same options are available as for the API server's public port, but a
certificate from your own issuer or `Secret` must be valid for
`kargo-api-internal.<namespace>.svc`. Public certificate authorities do not
issue certificates for in-cluster names, so it must come from a private CA. If
the controller does not already trust that CA, supply it using
`controller.cabundle`.

```yaml
api:
  internal:
    tls:
      certManager:
        issuerRef:
          name: my-private-issuer
          kind: ClusterIssuer
```

To serve plain HTTP on the internal port, regardless of the public port's
settings:

```yaml
api:
  internal:
    tls:
      enabled: false
```

#### Terminating TLS

If you have opted out of all the chart's built-in TLS options, but TLS is
terminated upstream from the API server by a component such as a reverse proxy,
load balancer, or `Ingress` controller using a wildcard certificate, Kargo will be
unable to infer from its own configuration that any generated URLs should use
HTTPS.

For such cases, you can explicitly declare that TLS is terminated upstream and
Kargo will sort out the rest:

```yaml
api:
  tls:
    enabled: false
    terminatedUpstream: true
```

:::info

If you exercise any of the chart's built-in TLS configuration options,
setting `terminatedUpstream` is never required.

:::

### API Ingress

:::info

Instead of making use of an `Ingress` resource, you can also expose the API
server using a `LoadBalancer` or `NodePort` service type. Refer to the
[API Service](#api-service) section for more information.

:::

By default, Kargo will not create an `Ingress` resource for the API server
and will only be accessible within the cluster or through the API server's
[`Service` resource](#api-service). To expose the API server to the internet,
an `Ingress` resource can be created.

:::caution

Enabling the API server Ingress without proper configuration can expose the API
server to the internet in an insecure manner. Refer to the
[Secure Configuration](../40-security/10-secure-configuration.md) section for
more information on securing the API server.

:::

To configure the API server to use an `Ingress` resource, set the following
configuration:

```yaml
api:
  ingress:
    enabled: true
    ingressClassName: nginx
```

#### Ingress TLS

By default, Kargo enables TLS on the `Ingress` resource, using a certificate
that [cert-manager](https://cert-manager.io/) issues from a CA it creates for
the chart. Browsers will not trust that CA.

:::note

With the default configuration, cert-manager must be installed in the cluster.

:::

To have cert-manager issue the certificate from an issuer of your choosing,
reference that issuer in the same form as a cert-manager `Certificate`'s
`spec.issuerRef`. This certificate names only the API server's public host, so
an ACME issuer, such as one backed by Let's Encrypt, works here:

```yaml
api:
  ingress:
    tls:
      certManager:
        issuerRef:
          name: letsencrypt
          kind: ClusterIssuer
```

To supply your own certificate instead, name an existing
[TLS `Secret`](https://kubernetes.io/docs/concepts/services-networking/ingress/#tls)
in the same namespace as the API server. The chart then creates no certificate
for the `Ingress` resource.

```yaml
api:
  ingress:
    tls:
      existingSecret: my-api-ingress-cert
```

### API Request Logs

The API server writes one log line per REST API request, naming the method,
path, status, duration, and the actor the request was authenticated as. Server
errors are logged at `ERROR` level and refused requests (`401` and `403`) at `INFO`
level. Everything else is logged at `DEBUG` level, so with the default
`api.logLevel` of `INFO`, routine requests are not logged.

To log every request at `INFO` level, without enabling debug logging for the
rest of the API server, set the following configuration:

```yaml
api:
  requestLog:
    allEnabled: true
```

#### Authentication Failures

A failed attempt to log in as the admin user is logged at `INFO` level as
`refused request`, with a status of `403` and the reason as `error`. A
successful one is logged at `INFO` level as `admin login successful`. The
password is never logged.

With OpenID Connect, logging in happens between the client and the identity
provider, so the API server never sees a failed login there. Those are recorded
by the identity provider (or by Dex, if enabled). What the API server does see
is the token presented with each request. A request whose token is missing,
expired, or fails verification is logged at `INFO` level as `refused request`
with a status of `401` and the reason as `error`.

#### Source IP Logging

By default, request logs do not include the address a request came from, since
the API server is typically behind a proxy that can log the same thing. To
include it, set the following configuration:

```yaml
api:
  requestLog:
    sourceIPEnabled: true
```

Each request log line, and anything else logged while handling the request,
then gains up to two fields:

- `sourceIP`: The address of the client, as far as the API server can establish
  it. Without [trusted proxies](#api-trusted-proxies), this is the address the
  request arrived from, which clients cannot choose.
- `forwardedFor`: The `X-Forwarded-For` chain the request arrived with, if any.
  It is logged as received and is only as trustworthy as whatever sent it.

:::note

IP addresses are personal data under several privacy regimes, which is why this
is opt-in. Check your retention obligations before enabling it.

:::

### API Trusted Proxies

If the API server is behind an ingress controller, a load balancer, or a service
mesh sidecar, the address a request arrives from is that proxy's. For the API
server to determine the client's address instead (for example, for
[source IP logging](#source-ip-logging)), list the proxies as trusted:

```yaml
api:
  # The addresses of your ingress controller or load balancer, not the whole
  # Pod network.
  trustedProxies:
    - 10.0.12.34
    - 10.0.13.0/28
  # Only if every trusted proxy sets or overwrites this header.
  clientIPHeader: CF-Connecting-IP
```

When a request arrives from a trusted proxy, the client's address is the value
of the client IP header, if one is configured and the request carries a valid
address in it. Otherwise, it is the rightmost `X-Forwarded-For` entry that is
not a trusted proxy. Every entry to the right of that one was added by a proxy
you trust, so the client cannot have chosen it. Requests arriving from any other
address are attributed to that address, so clients that bypass your proxies
cannot use either header to pick their own address.

:::caution

Every address you trust can choose the client address of the requests it sends.
Trusting a broad range, such as the whole Pod network, lets any Pod that calls
the API server directly choose its own.

Likewise, only name a client IP header that every trusted proxy sets or
overwrites. A proxy that passes the header through from the client lets the
client choose its own address.

:::

## Git Configuration

Kargo supports a number of Git-related configurations that can be set at
installation time.

### Default Commit Author

To set the default commit author Kargo will use when committing changes using
the [`git-commit` Promotion step](../../50-user-guide/60-reference-docs/30-promotion-steps/git-commit.md),
the following configuration can be set (shown here with the default values):

```yaml
controller:
  gitClient:
    name: Kargo
    email: no-reply@kargo.io
```

### Signing Commits

To sign commits made by Kargo, a reference to a `Secret` (in the same namespace
as Kargo is installed to) containing a signing key can be configured. The key
should be a GPG key in ASCII-armored format  without a passphrase, under the
key `signingKey`.

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: kargo-git-signing-key
type: Opaque
data:
  signingKey: <base64-encoded-ascii-armored-gpg-key>
```

The `Secret` can then be referenced in the Kargo configuration.

```yaml
controller:
  gitClient:
    signingKeySecret:
      name: kargo-git-signing-key
      type: gpg
```

:::note

When using a signing key, the `gitClient.name` and `gitClient.email`
configuration options must match the name and email associated with the GPG
key.

:::

### Git Client Configuration

As an alternative to configuring the Git client at install time via the Helm
chart, the same settings -- committer identity and signing key -- can be
configured at runtime through the `ClusterConfig` resource. This is especially
useful for managed environments where the Helm values are not directly
controlled by the Kargo operator.

When configured, `ClusterConfig` settings take precedence over the
Helm-provisioned defaults.

**Step 1: Create a Secret**

Create a system-level Secret (via the Settings page's **System Secrets** tab,
the CLI, or `kubectl`) containing the GPG signing key:

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: my-gpg-key
  namespace: <system-resources-namespace>
type: Opaque
data:
  signingKey: <base64-encoded-ascii-armored-gpg-key>
```

**Step 2: Reference it from ClusterConfig**

Edit the `ClusterConfig` resource (via the Settings page's **Cluster Config**
tab or `kubectl`) to reference the Secret:

```yaml
apiVersion: kargo.akuity.io/v1alpha1
kind: ClusterConfig
metadata:
  name: cluster
spec:
  gitClient:
    name: Kargo
    email: no-reply@kargo.io
    signingKeySecret:
      name: my-gpg-key
```

The next promotion that clones a Git repository will pick up the new
configuration automatically -- no restart is required.

:::note

When using a signing key, the `gitClient.name` and `gitClient.email` values
must match the name and email associated with the GPG key.

:::

### Push Integration Policy

When the [`git-push`](../../50-user-guide/60-reference-docs/30-promotion-steps/git-push.md)
promotion step pushes to a remote branch that has new commits the local branch
doesn't have, it must integrate those remote changes first. The push integration
policy controls how this integration is performed.

Four options are available, forming a spectrum from least to most conservative:

- `AlwaysRebase`: Unconditionally rebases local commits onto the remote
  branch. This preserves linear history but may re-sign commits that Kargo did
  not author or strip existing signatures from commits.

- `RebaseOrMerge`: Rebases local commits when a signature-trust analysis
  determines it is safe, and falls back to a merge commit otherwise. This
  preserves linear history when possible without undermining trust.

- `RebaseOrFail`: Rebases local commits when the signature-trust analysis
  determines it is safe, and fails the push step otherwise. This puts
  constraints on promotion process design and treats the failure scenario as
  worthy of human investigation.

- `AlwaysMerge`: Unconditionally creates a merge commit to integrate remote
  changes. This is the most conservative option — it never touches existing
  commits and always preserves original signatures.

The default is `RebaseOrMerge`. To rely on unconditional rebase behavior
instead, set the policy explicitly:

```yaml
controller:
  gitClient:
    pushIntegrationPolicy: AlwaysRebase
```

:::caution

For more information about the security implications of this setting, see
[Secure Configuration](../40-security/10-secure-configuration.md#push-integration-policy).

:::

### GitHub Push Settings

The [`github-push`](../../50-user-guide/60-reference-docs/30-promotion-steps/github-push.md)
promotion step has two system-level settings:

#### Maximum Revisions

The maximum number of commits that `github-push` will replay via the GitHub API
in a single push. This is a safety guardrail against accidentally replaying
large numbers of commits, which would consume API rate limit budget.

The default is 10.

```yaml
controller:
  githubPush:
    maxRevisions: 20
```

#### Verify Untrusted Commits

By default, `github-push` only withholds author/committer information (which
results in a verified commit) for commits signed by a trusted key. When this
option is enabled, author/committer information is withheld for __all__ commits,
causing GitHub to sign every commit regardless of trust.

```yaml
controller:
  githubPush:
    verifyUntrustedCommits: true
```

:::warning

This option manufactures trust where none exists. It tells GitHub to vouch for
commits that Kargo cannot independently verify. Enable this only if your
organization values the verified badge for policy compliance and accepts that
verification no longer reflects genuine cryptographic trust.

:::

## Argo CD Configuration

Kargo supports a number of Argo CD-related configurations that can be set at
installation time.

### Disabling the Argo CD Integration

By default, Kargo will enable the Argo CD integration, which configures Kargo
to work with `Application` resources created by Argo CD. This can be disabled
as follows:

```yaml
controller:
  argocd:
    integrationEnabled: false
```

When disabled, the controller will not watch Argo CD `Application` resources
and disable Argo CD specific features.

:::info

If the integration is enabled without Argo CD installed, the controller will
disable the Argo CD specific features on boot. Explicitly disabling is preferred
if this integration is not desired, as it will grant fewer permissions to the
controller.

:::

### Argo CD Namespace

By default, Kargo expects Argo CD to be installed to the `argocd` namespace,
which is also the default namespace it will use for `Application` resources
if a namespace is not specified in the
[`argocd-update` Promotion step](../../50-user-guide/60-reference-docs/30-promotion-steps/argocd-update.md).

If you want to use a different default namespace, this can be configured as
follows:

```yaml
controller:
  argocd:
    namespace: argocd
```

In certain cases, you may not want Kargo to be able to look up Argo CD resources
in other namespaces than the configured default. This can be enforced by setting
the following configuration:

```yaml
controller:
  argocd:
    watchArgocdNamespaceOnly: true
```

When enabled, the controller will only watch for `Application` resources in the
namespace specified by `controller.argocd.namespace`.

## Argo Rollouts Configuration

### Disabling the Argo Rollouts Integration

By default, Kargo will enable the Argo Rollouts integration, which configures
Kargo to work with `AnalysisRun` resources created as part of the
[verification feature](../../50-user-guide/20-how-to-guides/40-working-with-stages.md#verification).

This can be disabled as follows:

```yaml
api:
  rollouts:
    integrationEnabled: false
controller:
  rollouts:
    integrationEnabled: false
```

When disabled, the controller will not reconcile Argo Rollouts `AnalysisRun`
resources and attempts to verify Stages via `Analysis` will fail.

:::info

If the integration is enabled without Argo Rollouts installed, the controller
will disable the Argo Rollouts specific features on boot. Explicitly disabling
is preferred if this integration is not desired, as it will grant fewer
permissions to the controller.

:::

### Logs from Job Metrics

For those utilizing Argo Rollouts integration for verifications,
[job metrics](https://argoproj.github.io/argo-rollouts/analysis/job/) stand out
as an especially useful feature because they are implemented as Kubernetes
[`Job`s](https://kubernetes.io/docs/concepts/workloads/controllers/job/), which
give users the flexibility to define any arbitrary post-promotion tests they'd
like to run against a `Stage` by simply providing appropriate `Job` specs
[as described here](../../50-user-guide/20-how-to-guides/60-verification.md#configuring-analysistemplates).
In cases such as these, access to logs produced by the `Job`'s underlying `Pod`
is helpful for debugging purposes and for understanding results.

Since it's common for multiple Kargo controllers to be deployed to many
different clusters, such logs need to be aggregated in a centralized location
for the API server to access them and, in-turn, stream them to the Kargo UI or
CLI. Rather than build support for many different logging stacks, Kargo has
settled on a "lowest common denominator" approach: The API server can stream
any logs that it can access via an HTTP GET request.

To facilitate this, operators may, at the time of installation, provide a URL
template that the API server can use to construct the URL for any job metric logs
as a function of `project` (name), `namespace` (always equal to the `Project`'s
name), `shard`, `stage` (name), `analysisRun` (name), `metricName`,
`jobNamespace`, `jobName`, and `container` (name).

A token can be specified by referencing a Kubernetes `Secret` that is managed
"out of band." HTTP headers may also be specified, and may reference the token
if one is provided.

Example:

```yaml
api:
  rollouts:
    integrationEnabled: true
    logs:
      enabled: true
      urlTemplate: https://logs.kargo.example.com/${{project}}/${{analysisRun}}/${{jobName}}/${{container}}
      tokenSecret:
        name: kargo-logs-token
        key: token
      httpHeaders:
        Authentication: "Bearer ${{ token }}"
```

:::note

This "lowest common denominator" approach to streaming job metric logs does
leave it as an exercise for the Kargo administrator to arrange for the
forwarding and storage of applicable logs.

Users of Kargo via the [Akuity Platform](https://akuity.io/akuity-platform),
however, will have this seamlessly handled for them.

:::

:::note

For more information, refer to the
[chart documentation](https://github.com/akuity/kargo/blob/main/charts/kargo/README.md).

:::

## Warehouse Performance

### Tuning Reconciliation Intervals

If your cluster contains many `Warehouse` resources, which periodically poll
artifact repositories, or if developers have
[configured any of those `Warehouse`s poorly](../../50-user-guide/20-how-to-guides/30-working-with-warehouses.md#performance-considerations),
you may wish to reduce the frequency with which all `Warehouse`s execute their
artifact discovery processes (i.e. You may wish to _increase_ the minimum
polling interval.)

:::info

Developers can tune this interval on individual `Warehouse` resources, but the
effective interval for any `Warehouse` will be the _greater_ of any specified
there and the minimum specified here. i.e. Developers cannot configure a
`Warehouse`'s artifact discovery process to run more frequently than you permit.

:::

:::note

If you do this, you will increase the average time required for every
`Warehouse` to notice new artifacts. You can compensate for this by configuring
`Warehouse` artifact discovery processes to be
[triggered by webhooks](../35-cluster-configuration.md#triggering-artifact-discovery-using-webhooks).

:::

```yaml
controller:
  reconcilers:
    warehouses:
      minReconciliationInterval: 15m
```

### Tuning Concurrent Reconciliation Limits

By default, Kargo will reconcile up to four resources of the same kind
concurrently (e.g. four `Stage` resources at a time). It is possible to tune
this limit by setting a new global value, or by setting a limit per resource
kind:

```yaml
controller:
  reconcilers:
    # Global setting
    maxConcurrentReconciles: 4

  managementController:
    # Kind specific setting
    namespaces:
      maxConcurrentReconciles: 2
```

:::note

For a list of resource kinds that can be configured, refer to the
[chart documentation](https://github.com/akuity/kargo/blob/main/charts/kargo/README.md).

:::

### Image Metadata Caching

Kargo can cache container image metadata more aggressively using image tags as
keys (instead of digests). This can significantly improve performance by
reducing API calls to container image registries, but is safest to do when
images are known to use "immutable" tags (i.e. existing tags are never
overwritten).

Operators may select one of four policies regarding caching image metadata by
tag:

- `Forbid`: Container image subscriptions may not cache image metadata by tag.
  This is silently enforced. Subscriptions that opt into caching image metadata
  by tag will be treated as if they had not.

- `Allow` Individual container image subscriptions may choose whether to cache
  image metadata by tag. This option leaves the decision in the hands of
  developers.

  :::info

  For purposes of backwards compatibility, `Allow` is the default policy.

  :::

- `Require`: Container image subscriptions MUST explicitly opt into caching
  image metadata by tag or their artifact discovery processes will fail.
  Requiring explicit opt-in is tantamount to soliciting acknowledgement from
  developers that caching image metadata by tag is in effect. This is intended
  to minimize the possibility of surprise at any stale results from an image
  discovery process. This option sacrifices some small degree of usability for
  safety.

- `Force`: Caching image metadata is silently enforced. Subscriptions that to
  not opt into caching image metadata by tag will be treated as if they had.

  :::info

  This is the recommended policy in an immutable-tags-only environment.

  :::

Example configuration to allow (but not require) individual container image
subscriptions to cache image metadata by tag:

```yaml
controller:
  images:
    cache:
      cacheByTagPolicy: Allow
```

Example configuration to silently enforce caching image metadata by tag:

```yaml
controller:
  images:
    cache:
      cacheByTagPolicy: Force
```

For more information on how to use this feature, see the
[Performance Considerations](../../50-user-guide/20-how-to-guides/30-working-with-warehouses.md#caching-image-metadata-by-tag)
section of the user guide.

## Database Configuration

Kargo requires a PostgreSQL database and keeps some of its state in it.
`Freight` resources live there, managed through Kargo's API rather than as
Kubernetes resources. The management controller mirrors Projects, Stages, and Promotions into it, with Kubernetes
remaining their source of truth; Promotion rows are kept as a history after
the Promotions themselves are garbage collected, and a Promotion deleted
before it finished is recorded as aborted. Targets live only there,
managed through Kargo's API rather than as Kubernetes resources. The chart provides that database, either
the minimal PostgreSQL bundled with the chart or a reference to an external
one, and points the components that use it at whichever is configured. One
of the two must be configured: the chart fails to render without a database.

:::note
A Target belongs to the Project it is named under. Deleting a Project does not
yet delete its Targets, so a Project re-created under the same name has the
Targets of the one it replaced. Back up the database together with the
cluster, since Freight and Targets live only in the database.

Target is no longer a custom resource, and the chart no longer installs a CRD
for it. Upgrading removes the `targets.kargo.akuity.io` CRD and, with it, any
Target custom resources created by earlier versions; they are not migrated.
Recreate the Targets you still need through the API after upgrading.
:::

### Bundled PostgreSQL

By default, the chart runs a single, unreplicated PostgreSQL instance with no
backups or tuning, meant for evaluation and development. Its `kargo` user's
password is required:

```yaml
database:
  postgres:
    password: <database password>
```

To keep the password out of your values, create a Secret in Kargo's namespace
holding it under the key `password` and reference that instead:

```yaml
database:
  postgres:
    existingSecret: <name of your Secret>
```

### External PostgreSQL

To use your own PostgreSQL, disable the bundled instance and point the chart at
a Secret in Kargo's namespace holding the connection string:

```yaml
database:
  postgres:
    enabled: false
  external:
    secretName: <name of your Secret>
    secretKey: connectionString
```

The connection string is a PostgreSQL URL such as
`postgres://user:password@host:5432/kargo?sslmode=require`. `secretKey` names
the key within the Secret that holds it and defaults to `connectionString`.

## Garbage Collection

Kargo includes a garbage collector that automatically removes old `Freight` and
`Promotion` resources. The garbage collector offers a number of configuration
options to manage the retention of these resources.

### Disabling the Garbage Collector

By default, the garbage collector is enabled. To disable it, set the following
configuration:

```yaml
garbageCollector:
  enabled: false
```

:::caution

Disabling the garbage collector will result in old `Freight` and `Promotion`
resources accumulating in the cluster. This can lead to increased resource
usage and potential performance issues. Therefore, this is typically not
recommended and should only be done with caution.

:::

### Scheduling the Garbage Collection

By default, the garbage collector runs hourly. This can be configured
using a cron expression:

```yaml
garbageCollector:
  # Changes garbage collection to run every 24 hours at midnight
  schedule: "0 0 * * *"
```

### Retention Settings

The garbage collector offers settings to control the retention of `Promotion` and
`Freight` resources.

#### Promotion Retention

For each `Stage`, the garbage collector identifies the oldest `Promotion` that
is still in a non-terminal phase (i.e., not `Succeeded` or `Failed`). It then
retains up to `maxRetainedPromotions` that are _older_ than this non-terminal
`Promotion`. Any `Promotion` resources beyond this retention limit are eligible
for deletion, but will only be deleted if they have reached the
`minPromotionDeletionAge`. This means the actual number of retained `Promotion`
resources may exceed `maxRetainedPromotions` if some would-be-deleted
`Promotion` resources have not yet reached the minimum age. If all `Promotion`
resources for a `Stage` are in a terminal phase, the garbage collector simply
retains the most recent `maxRetainedPromotions` and considers the rest for
deletion (subject to the minimum age criterion).

#### Freight Retention

For each `Warehouse`, the garbage collector identifies the oldest `Freight` that
is still in use by any `Stage`. It then retains up to `maxRetainedFreight` that
are _older_ than this in-use `Freight`. Any `Freight` resources beyond this
retention limit are eligible for deletion, but will only be deleted if they have
reached the `minFreightDeletionAge`. This means the actual number of retained
`Freight` resources may exceed `maxRetainedFreight` if some would-be-deleted
`Freight` resources have not yet reached the minimum age. If no `Freight` from a
`Warehouse` is currently in use, the garbage collector simply retains the most
recent `maxRetainedFreight` and considers the rest for deletion (subject to the
minimum age criterion).

```yaml
garbageCollector:
  # The minimum age a Promotion must be before considered eligible for garbage
  # collection. This is a duration string (e.g. 336h for 14 days).
  minPromotionDeletionAge: 336h
  # The ideal maximum number of Promotions OLDER than the oldest Promotion in a
  # non-terminal phase (for each Stage) that may be spared by the garbage
  # collector.
  maxRetainedPromotions: 20

  # The minimum age Freight must be before considered eligible for garbage
  # collection. This is a duration string (e.g. 336h for 14 days).
  minFreightDeletionAge: 336h
  # The ideal maximum number of Freight OLDER than the oldest still in use
  # (from each Warehouse) that may be spared by the garbage collector.
  maxRetainedFreight: 20
```

:::note

`Promotion` resources are only deleted if they are in a terminal state (i.e.
`Succeeded` or `Failed`). `Freight` resources are only deleted if they are not
actively in use by any `Stage`.

In both cases, this holds true even if the resource is older than the minimum
deletion age.

:::
