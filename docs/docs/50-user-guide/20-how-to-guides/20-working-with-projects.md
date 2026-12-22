---
description: Learn how to work effectively with Projects
sidebar_label: Working with Projects
---

# Working with Projects

Each Kargo project is represented by a cluster-scoped Kubernetes resource of
type `Project`. Reconciliation of such a resource effects all boilerplate
project initialization, including the creation of a specially-labeled
`Namespace` with the same name as the `Project`. All resources belonging to a
given `Project` should be grouped together in that `Namespace`.

A minimal `Project` resource looks like the following:

```yaml
apiVersion: kargo.akuity.io/v1alpha1
kind: Project
metadata:
  name: example
```

:::note

Deletion of a `Project` resource results in the deletion of the corresponding
`Namespace`. For convenience, the inverse is also true -- deletion of a
project's `Namespace` results in the deletion of the corresponding `Project`
resource.

:::

:::info

There are compelling advantages to using `Project` resources instead of
permitting users to create `Namespace` resources directly:

* The required label indicating a `Namespace` is a Kargo project cannot be
forgotten or misapplied.

* Users can be granted permission to indirectly create `Namespace` resources for
Kargo projects _only_ without being granted more general permissions to create
_any_ new `Namespace` directly.

* Boilerplate configuration is automatically created at the time of `Project`
creation. This includes things such as project-level RBAC resources and
`ServiceAccount` resources.

:::

## Project Configuration

A `ProjectConfig` resource defines project-level configuration for an associated
`Project`. This includes
[promotion policies](#promotion-policies)
that describe which `Stage`s are eligible for automatic promotion of newly
available `Freight`,
[auto-rollback](#auto-rollback) configuration for automatically reverting a
`Stage` to a previously verified `Freight` when verification fails, and
[promotion windows](#promotion-windows) that gate _when_ promotions may be
created.

The `ProjectConfig` resource must have the same name as its associated `Project`
and be created in the `Namespace` of the `Project`. This separation of
configuration from the `Project` resource enables more granular RBAC control.
Users can be granted permission to modify project configurations via
`ProjectConfig` resources without necessarily having broader access to `Project`
resources themselves.

### Promotion Policies

A `ProjectConfig` resource can contain multiple promotion policies. Each policy
is defined by a `stageSelector` and an `autoPromotionEnabled` flag. The
`stageSelector` specifies which `Stage`s the policy applies to, and the
`autoPromotionEnabled` flag indicates whether automatic promotion is enabled for
those `Stage`s. In Kargo Enterprise, a policy can also include an `autoRollback`
field to configure [automatic rollback](#auto-rollback).

:::info[Not what you were looking for?]

This section focuses only on _enabling or disabling_ auto-promotion for specific
`Stage`s through Project-level configuration. For `Stage`-level controls over
_which_ `Freight` are eligible for auto-promotion when enabled, refer to the
[Auto-Promotion](./40-working-with-stages.md#auto-promotion) section of our
Working with Stages guide.

:::

#### Basic Promotion Policy

In the example below, the `test` and `uat` `Stage`s are eligible for automatic
promotion of newly available `Freight`, but any other `Stage`s in the `Project`
are not:

```yaml
---
apiVersion: kargo.akuity.io/v1alpha1
kind: Project
metadata:
   name: example
---
apiVersion: kargo.akuity.io/v1alpha1
kind: ProjectConfig
metadata:
  name: example
  namespace: example
spec:
  promotionPolicies:
  - stageSelector:
      name: test
    autoPromotionEnabled: true
  - stageSelector:
      name: uat
    autoPromotionEnabled: true
```

#### Advanced Promotion Policies with Selectors

Kargo supports more flexible ways to specify which `Stage`s a promotion policy
applies to, using either pattern matching or label selectors.

:::warning

Pattern and label matching introduce security considerations. Users with
appropriate permissions could potentially create resources with names or labels
deliberately crafted to match patterns, bypassing intended promotion controls.
Using [exact names](#basic-promotion-policy) provides the most secure option.

:::

##### Using Stage Selectors with Patterns

You can use the `stageSelector` field with pattern matching to apply a promotion
policy to multiple `Stage`s that match a specific pattern:

```yaml
---
apiVersion: kargo.akuity.io/v1alpha1
kind: Project
metadata:
  name: example
---
apiVersion: kargo.akuity.io/v1alpha1
kind: ProjectConfig
metadata:
  name: example
  namespace: example
spec:
  promotionPolicies:
  - stageSelector:
      # Apply to a specific stage by exact name
      name: prod-east
    autoPromotionEnabled: false
  - stageSelector:
      # Apply to all stages matching a regex pattern
      name: "regex:test-.*"
    autoPromotionEnabled: true
  - stageSelector:
      # Apply to all stages matching a glob pattern
      name: "glob:dev-*"
    autoPromotionEnabled: true
```

The pattern matching supports:

- Exact name matching (when no prefix is used)
- Regex patterns with prefix `regex:` or `regexp:`
- Glob patterns with prefix `glob:`

##### Using Stage Selectors with Labels

You can also use
[Kubernetes-style label selectors](https://kubernetes.io/docs/concepts/overview/working-with-objects/labels/#resources-that-support-set-based-requirements)
to apply a promotion policy to `Stage`s with specific labels:

```yaml
---
apiVersion: kargo.akuity.io/v1alpha1
kind: Project
metadata:
  name: example
---
apiVersion: kargo.akuity.io/v1alpha1
kind: ProjectConfig
metadata:
  name: example
  namespace: example
spec:
  promotionPolicies:
  - stageSelector:
      matchLabels:
        environment: development
    autoPromotionEnabled: true
  - stageSelector:
      matchExpressions:
      - key: environment
        operator: In
        values: ["development", "staging"]
    autoPromotionEnabled: true
```

#### Using Stage Selectors with Patterns and Labels

The [name](#using-stage-selectors-with-patterns) and
[label](#using-stage-selectors-with-labels) selectors can be combined, in which
case a `Stage` must match both the name and label selectors to be eligible for
automatic promotion:

```yaml
---
apiVersion: kargo.akuity.io/v1alpha1
kind: Project
metadata:
  name: example
---
apiVersion: kargo.akuity.io/v1alpha1
kind: ProjectConfig
metadata:
  name: example
  namespace: example
spec:
  promotionPolicies:
  - stageSelector:
      name: glob:prod-*
      matchLabels:
        example.org/allow-auto-promotion: "true"
```

In the example above, the promotion policy applies to all `Stage`s with the
`example.org/allow-auto-promotion: "true"` label and names matching the
`glob:prod-*` pattern.

#### Policy Evaluation Order

Promotion policies are evaluated in the order they're listed, and only the
first policy whose `stageSelector` matches a `Stage` is applied. Any later
policies that also match are ignored. This applies to all policy settings,
including `autoPromotionEnabled` and `autoRollback`.

When a `Stage` could match more than one policy, list the most specific
selectors first. For example, to control auto-promotion and auto-rollback
with separate labels:

```yaml
---
apiVersion: kargo.akuity.io/v1alpha1
kind: Project
metadata:
  name: example
---
apiVersion: kargo.akuity.io/v1alpha1
kind: ProjectConfig
metadata:
  name: example
  namespace: example
spec:
  promotionPolicies:
  - stageSelector:
      matchLabels:
        example.org/auto-promote: "true"
        example.org/auto-rollback: "true"
    autoPromotionEnabled: true
    autoRollback: {}
  - stageSelector:
      matchLabels:
        example.org/auto-promote: "true"
    autoPromotionEnabled: true
  - stageSelector:
      matchLabels:
        example.org/auto-rollback: "true"
    autoRollback: {}
```

:::note

`autoRollback` is a Kargo Enterprise feature and is ignored in Kargo OSS.

:::

#### Auto-Rollback

<Enterprise />
<Beta />

When verification fails on a `Stage`, Kargo can automatically promote that
`Stage` back to its most recently verified `Freight` — its *stable Freight* —
without manual intervention. This reduces mean time to recovery (MTTR) by
eliminating the need for a human to notice, decide, and trigger a rollback.

##### How it works

Each time `Freight` is successfully verified in a `Stage`, the Freight name 
is recorded into the `Stage`'s metadata as its *stable Freight*, the 
known-good version it will roll back upon problems with future verifications
and promotions. When a subsequent verification or promotion fails, the
controller automatically creates a new `Promotion` targeting that stable
`Freight`. The rollback `Promotion` follows the same promotion steps as any
normal `Promotion`.

To enable auto-rollback, add an `autoRollback` field to any entry in the
`promotionPolicies` stanza of a `ProjectConfig`. The `stageSelector` field
supports the same exact names, regex patterns, glob patterns, and label
selectors described in
[Advanced Promotion Policies with Selectors](#advanced-promotion-policies-with-selectors):

```yaml
apiVersion: kargo.akuity.io/v1alpha1
kind: ProjectConfig
metadata:
  name: my-project
  namespace: my-project
spec:
  promotionPolicies:
  - stageSelector:
      name: prod
    autoRollback: {}
```

##### Stable Freight

Kargo tracks a *stable Freight* for each `Warehouse` a `Stage` subscribes to.
The stable Freight is updated whenever `Freight` passes verification in that 
`Stage`. When a subsequent promotion or verification of a different `Freight`
fails, the rollback controller automatically creates a new `Promotion` back
to the stable Freight. The stable Freight is recorded in the `Stage`'s status:

```yaml
status:
  metadata:
    stableFreight:
      Warehouse/my-warehouse: abc1234...
```

##### Rollback Promotions

A rollback `Promotion` is functionally identical to a normal `Promotion` and
follows the same promotion steps. It is distinguishable from regular promotions
by the annotation `kargo.akuity.io/rollback: "true"`. Promotion steps can
inspect the `ctx.meta.promotion.rollback` boolean to behave differently during
a rollback, for example to skip manual approval steps or send a high-severity
alert:

```yaml
steps:
- if: "${{ ctx.meta.promotion.rollback }}"
  uses: send-message
  config:
    channel:
      kind: MessageChannel
      name: slack
    message: "${{ ctx.stage }} was rolled back to ${{ ctx.targetFreight.name }}"
```

`autoRollback` has two sub-fields that control which terminal phases trigger a
rollback:

| Field | Accepted values | Default |
|---|---|---|
| `onVerification` | `Failed`, `Error` | `[Failed]` |
| `onPromotion` | `Failed`, `Errored` | `[]` |

`Failed` means the process ran to completion and produced a definitive negative
result. For example, an `AnalysisRun` metric that exceeded its failure
threshold. `Error`/`Errored` means the process was unable to complete due to a
transient or unknown problem. For example, a network timeout, a missing secret,
or invalid auth credentials. Whether to roll back on errors is a judgment call:
the `Freight` itself may be fine, and retrying the promotion or verification
might succeed.

:::warning

The spelling difference between `Errored` (promotion) and `Error`
(verification) is intentional — the latter draws from `AnalysisRun` phase
enums.

:::

To roll back on both failed and errored verifications:

```yaml
spec:
  promotionPolicies:
  - stageSelector:
      name: prod
    autoRollback:
      onVerification:
      - Failed
      - Error
```

To enable rollback on promotion outcomes as well:

```yaml
spec:
  promotionPolicies:
  - stageSelector:
      name: prod
    autoRollback:
      onPromotion:
      - Failed
      - Errored
```

:::note

`onPromotion` defaults to `[]` because promotions can fail for infrastructure
reasons entirely unrelated to the `Freight` — for example, an expired
credential or a network timeout. Enable it only when promotion failures
reliably reflect a problem with the `Freight` itself.

:::

##### Auto-Rollback with Auto-Promotion

A rollback `Promotion` is subject to the same
[auto-promotion hold](./40-working-with-stages.md#auto-promotion) mechanism as
any other `Promotion`. In practice, this means that on a `Stage` with both 
auto-rollback and auto-promotion enabled, a rollback triggered by a failed
verification or promotion will suspend auto-promotion for the affected freight
request. Kargo will not automatically promote any newer `Freight` for that
origin, including the one that caused the failure. Holds provides the
opportunity to investigate the failure before automation recreates it,
preventing flapping from a stable to possibly faulty versions.

To resume auto-promotion for the affected freight request, promote that
freight request's current candidate `Freight`. See
[Lifting a hold](./40-working-with-stages.md#auto-promotion).

##### Settled state

An automated rollback Promotion will only be created when the `Stage` is in
a "settled" state, meaning there are no `Promotion`s currently Running or
Pending. This allows for the queued Promotions to run and potentially resolve
the verification failure, preventing unnecessary rollbacks and avoids
conflicts with in-flight manual or automated promotions.

##### Multi-Origin Stages

Stages that request Freight from multiple origins have a stable Freight
recorded for each origin individually. When a verification fails, auto-rollback
identifies the origin implicated in that failure and issues a rollback
Promotion for that origin only, leaving the Stage's other freight requests
untouched.

It is possible for users to issue multiple back-to-back Promotions for
different origins, and for none of the Promotions to pass verification.
Since auto-rollbacks will wait for all Promotions to settle before rolling
back, it's not possible to tell if the only the _first_ promoted origin
caused the problem, all of them, or a subset. In this scenario, the system
will rollback each origin back to its stable Freight, in the order that they
deviated (promoted) from their stable Freight until either (a) verification
passes again, or (b) every origin has been rolled back to its stable Freight,
whichever comes first.

##### Other Considerations

- **Maximum failure age:** automated rollbacks ignores failed verifications
  or promotions whose completion time is older than 20 minutes. This prevents
  spurious rollbacks from historical failures when auto-rollback is first
  enabled on a `Stage` that is not in a clean state.

- **No rollbacks of rollbacks:** If a rollback `Promotion` itself fails, the
  controller does not create another rollback `Promotion` for that same Freight.
  This prevents infinite rollback loops.

- **No stable Freight:** If a `Stage` has never successfully verified any
  `Freight`, there is nothing to roll back to and no rollback `Promotion` is
  created.

### Promotion Windows

<Enterprise />
<Beta />

A `ProjectConfig` can define `promotionWindows` that gate _when_ `Promotion`s
may be created for the Project's `Stage`s. A window is either an **allow**
window (promotions are permitted only while it is active) or a **deny** window,
i.e. a _freeze_ (promotions are forbidden while it is active). Windows can be
one-shot or recurring, and can target specific `Stage`s with a `stageSelector`
using the same exact names, patterns, and label selectors described in
[Advanced Promotion Policies with Selectors](#advanced-promotion-policies-with-selectors).

```yaml
apiVersion: kargo.akuity.io/v1alpha1
kind: ProjectConfig
metadata:
  name: my-project
  namespace: my-project
spec:
  promotionWindows:
  - name: prod-business-hours
    kind: Allow
    stageSelector:
      name: prod
    rrule: FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR
    dtstart: "TZID=America/New_York:20260105T090000"
    dtend: "TZID=America/New_York:20260105T170000"
```

Windows can also be configured cluster-wide on
[`ClusterConfig`](../../40-operator-guide/35-cluster-configuration.md#promotion-windows);
a `Stage`'s effective schedule is the union of all matching windows from both.
For the full field reference, scheduling syntax, allow/deny precedence, and the
`Stage` status Kargo publishes for a freeze, see the
[Promotion Windows](./45-promotion-windows.md) guide.

### Deep Links

A `ProjectConfig` can define links that the UI shows when viewing a `Freight`
or `Stage` in the `Project`, such as a link to release notes or to a
monitoring dashboard. `freightLinks` are shown on `Freight` and `stageLinks`
on `Stage`s.

Each link has the following fields:

| Name | Required | Description |
|------|----------|-------------|
| `title` | Y | The label displayed for the link. |
| `url` | Y | The link's URL. It may contain [expressions](../60-reference-docs/40-expressions.md) offset by `${{ }}`, evaluated against the resource being viewed as `freight` or `stage`. Fields use the same names as in the resource's YAML, for example `${{ stage.metadata.name }}`. A URL with no expressions is used as is. |
| `description` | N | A short description displayed alongside the link. |
| `if` | N | An expression offset by `${{ }}` and evaluated against the same resource. It must evaluate to `true` or `false`. The link is shown only when it evaluates to `true`. |

Expressions in deep links can use the
[expr-lang](https://expr-lang.org/docs/language-definition) built-ins and the
`quote()`, `unsafeQuote()`, `asYAML()` and `asJSON()` functions. Variables
such as `ctx` and `vars`, and the Kargo-specific functions described in the
[expressions reference](../60-reference-docs/40-expressions.md), such as
`secret()`, `sharedSecret()` and `warehouse()`, are **not** available.

:::note

Fields that are not set on the resource are `nil`, and a `nil` value appears
in a URL as the text `null`. Reach optional fields with `?.` and give them a
default with `??`, for example `${{ stage.metadata.labels?.team ?? "" }}`.

A link whose `url` or `if` fails to evaluate is not shown.

:::

```yaml
apiVersion: kargo.akuity.io/v1alpha1
kind: ProjectConfig
metadata:
  name: kargo-demo
  namespace: kargo-demo
spec:
  freightLinks:
  - title: Release notes
    url: https://github.com/example/app/releases/tag/${{ freight.images[0].tag }}
    if: ${{ len(freight.images ?? []) > 0 }}
  stageLinks:
  - title: Dashboard
    description: Grafana dashboard for this environment
    url: https://grafana.example.com/d/app?var-env=${{ stage.metadata.name }}
  - title: Production runbook
    url: https://wiki.example.com/runbooks/app
    if: ${{ stage.metadata.name == "prod" }}
```

Links can also be defined for every `Project` on
[`ClusterConfig`](../../40-operator-guide/35-cluster-configuration.md#deep-links).
Those are shown first, followed by the `Project`'s own links.

### Message Channels

<Enterprise />
<Beta />

Projects can define message channels to facilitate notifications and message sending as part of
their workflows. Message channels can be configured for various platforms, such as Slack, SMTP, or
HTTP webhooks.
Channels are defined using the `MessageChannel` custom resource. This can be done either by applying
YAML manifests or in the Kargo UI (also via YAML, though this will be made more user-friendly in
future releases).

Any message channel specification must include only a single channel type (e.g., Slack, SMTP, or
HTTP, not multiple) and an optional `secretRef` to a Kubernetes `Secret` containing any necessary
credentials.

#### Examples

##### Slack

This is an example `MessageChannel` configuration for Slack showing all options with annotations:

```yaml
apiVersion: ee.kargo.akuity.io/v1alpha1
kind: MessageChannel
metadata:
  name: test-env-slack
  # Must match the namespace of the Project
  namespace: kargo-demo
spec:
  # A reference to a Secret containing the Slack token. This is required for Slack. The Secret must
  # contain the following key:
  # - `apiKey`: The Slack token with permissions to post messages to the desired channel
  secretRef:
    # The `namespace` field is ignored for `MessageChannel` as it is only allowed to reference
    # Secrets in the same namespace
    name: slack-token
  # Configuration specific to Slack
  slack:
    # The channel ID to send messages to. This field is required
    channelID: C1234567890
```

##### SMTP

This is an example `MessageChannel` configuration for SMTP showing all options with annotations:

```yaml
apiVersion: ee.kargo.akuity.io/v1alpha1
kind: MessageChannel
metadata:
  name: engineering-team-smtp
  # Must match the namespace of the Project
  namespace: kargo-demo
spec:
  # A reference to a Secret containing the SMTP credentials. This is required for SMTP. The Secret
  # must contain the following keys:
  # - `username`: The SMTP username
  # - `password`: The SMTP password
  secretRef:
    # The `namespace` field is ignored for `MessageChannel` as it is only allowed to reference
    # Secrets in the same namespace
    name: smtp-credentials
  smtp:
    # The email address to use in the "From" field. This field is required
    from: no-reply@example.com
    # The default recipient email addresses. This field is optional and can be overridden. The first
    # address in the list will be the primary recipient, and any additional addresses will be CC'd.
    to: [you@example.com]
    # The SMTP server host. This field is required
    host: smtp.gmail.com
    # The SMTP server port. This field is required
    port: 587
    # Whether to use TLS when connecting to the SMTP server. This field is optional and defaults to
    # true
    useTLS: true
    # Whether to skip TLS certificate verification. This field is optional and defaults to false.
    # In most cases this should only be set to true for testing with self-signed certificates.
    insecureSkipVerify: false
```

##### HTTP

:::note

HTTP channels are only supported by
[`EventRouter`s](../60-reference-docs/90-events/100-notifications/10-configuring-routers.md). They
cannot be used with the [`send-message`](../60-reference-docs/30-promotion-steps/send-message.md)
promotion step. To make HTTP requests as part of a promotion workflow, use the
[`http`](../60-reference-docs/30-promotion-steps/http.md) promotion step instead.

:::

This is an example `MessageChannel` configuration for HTTP showing all options with annotations:

```yaml
apiVersion: ee.kargo.akuity.io/v1alpha1
kind: MessageChannel
metadata:
  name: webhook-endpoint
  # Must match the namespace of the Project
  namespace: kargo-demo
spec:
  # A reference to a Secret containing authentication credentials. This is optional for HTTP.
  # The Secret may contain one of the following keys:
  # - `bearerToken`: A plain token that will be sent as a Bearer authorization header
  # - `authorization`: A custom value that will be sent verbatim as the Authorization header
  secretRef:
    # The `namespace` field is ignored for `MessageChannel` as it is only allowed to reference
    # Secrets in the same namespace
    name: webhook-secret
  # Configuration specific to HTTP
  http:
    # The endpoint to send the HTTP request to. This field is required
    url: https://hooks.example.com/notify
    # The HTTP method to use. Defaults to POST. Allowed values: GET, POST, PUT, PATCH, DELETE
    method: POST
    # Additional HTTP headers to include in the request. This field is optional
    headers:
    - name: Content-Type
      value: application/json
    # Additional query parameters to include in the request URL. This field is optional
    queryParams:
    - name: source
      value: kargo
    # Maximum time to wait for the request to complete. Must be a valid Go duration string.
    # Defaults to "10s"
    timeout: 30s
    # Whether to skip TLS certificate verification. Should only be used for development or testing
    insecureSkipTLSVerify: false
    # An expr-lang expression to evaluate whether the request succeeded. Has access to
    # response.status, response.body, and response.headers. If omitted, any 2XX status code is
    # treated as success. Can be overridden per-message in the EventRouter output
    successExpression: "response.status >= 200 && response.status < 300"
    # An expr-lang expression to evaluate whether the request failed. Has access to
    # response.status, response.body, and response.headers. If omitted, any non-2XX status code is
    # treated as failure. Can be overridden per-message in the EventRouter output
    failureExpression: "response.status >= 400"
```

The `response.body` field will attempt to parse the response body as JSON or YAML if the
`Content-Type` response header indicates a JSON or YAML response. If parsing fails or the content
type is not JSON/YAML, `response.body` will be treated as a string containing the raw response body.

:::info

When using success or failure expressions, please note that the 429 response status code (Too Many
Requests) is reserved. Any response with this status code will never evaluate either expression as
it is used to automatically backoff and retry requests that exceed rate limits.

:::

## Namespace Adoption

At times, `Namespace`s may require specific configuration to
comply with regulatory or organizational requirements. To
account for this, Kargo supports the adoption of pre-existing
`Namespace`s that are labeled with `kargo.akuity.io/project: "true"`.
This enables pre-configuring such `Namespace`s according to your
own requirements.

:::info

Requiring a `Namespace` to have the `kargo.akuity.io/project: "true"` label to
be eligible for adoption by a new `Project` is intended to prevent accidental or
willful hijacking of an existing `Namespace`.

:::

The following example demonstrates adoption of a `Namespace` that's been
pre-configured with a label unrelated to Kargo:

```yaml
apiVersion: v1
kind: Namespace
metadata:
  name: example
  labels:
    kargo.akuity.io/project: "true"
    example.com/org: platform-eng
---
apiVersion: kargo.akuity.io/v1alpha1
kind: Project
metadata:
  name: example
spec:
  # ...
```

A user who creates a `Project` through the Kargo CLI or UI is normally made an
admin of that `Project`. This does not happen when the `Project` adopts an
existing `Namespace`. Whoever prepared the `Namespace` is responsible for
granting users access to the `Project`.

## Preventing Namespace Deletion

By default, when a Project is deleted, Kargo will attempt to delete the
corresponding Namespace. However, there are scenarios where you may want to
retain the namespace after the associated Project is removed whether it was
created by Kargo or adopted from an existing setup.

To achieve this, you can apply the following annotation to the `Namespace` or
the corresponding `Project` resource with
`kargo.akuity.io/keep-namespace: "true"`.

:::warning

An annotation on a `Project` goes away when the `Project` is deleted. If a
`Project` with the same name is created later, it adopts the retained
`Namespace`, and deleting that `Project` deletes the `Namespace` unless the
annotation is applied again. To keep a `Namespace` no matter what happens to
the `Project`s that use it, annotate the `Namespace` itself.

:::

## Interacting with Projects

Kargo provides tools to manage `Project`s using either its UI or
CLI. This section explains how to handle `Project`s effectively through both interfaces.

### Creating a Project

<Tabs groupId="create-project">
<TabItem value="ui" label="Using the UI" default>

1. Navigate to the Kargo UI and select <Hlt>New Project</Hlt> in the top right corner.

   A <Hlt>Form</Hlt> tab will appear where you can enter the name of your `Project`:

   ![create-project](img/create-project.png)

   Alternatively, you can define the `Project` and other related configurations using the <Hlt>YAML</Hlt> tab:

   ![create-project](img/create-project-2.png)

1. After completing the <Hlt>Form</Hlt> or defining the `Project` in the <Hlt>YAML</Hlt> tab, click <Hlt>Create</Hlt>. 

   The new `Project` will appear a card on the UI's home page:

   ![create-project](img/create-project-3.png)

</TabItem>
<TabItem value="cli" label="Using the CLI">

1. To create a `Project` using the CLI, run:

   ```bash
   kargo create project <project>
   ```

   Alternatively, define the `Project` in a YAML file, for example:

   ```yaml
   apiVersion: kargo.akuity.io/v1alpha1
   kind: Project
   metadata:
     name: <project>
   ```

   Save the file and run:

   ```shell
   kargo create -f <filename>
   ```

1. To verify creation of the `Project`, run:

   ```shell
   kargo get project <project>
   ```

</TabItem>
</Tabs>

### Deleting a Project

<Tabs groupId="delete-project">
<TabItem value="ui" label="Using the UI" default>

1. Select the `Project` you want to remove.

1. Go to the <Hlt>Settings</Hlt> in the top right corner of the `Project` view.

   ![delete-project](img/delete-project.png)

1. In the <Hlt>General</Hlt> tab, scroll down to the <Hlt>Delete Project</Hlt> section.

1. To confirm deletion, enter the `Project`'s name and click <Hlt>Delete</Hlt> to permanently remove it:

   ![delete-project](img/delete-project-2.png)

</TabItem>
<TabItem value="cli" label="Using the CLI">

To delete a `Project` using the CLI, run:

```shell
kargo delete project <project>
```

</TabItem>
</Tabs>
