---
description: Learn how to verify a Stage after Promotion
sidebar_label: Verifying Freight
---

# Verifying Freight in a Stage

Following a successful `Promotion` (i.e. the _process_ succeeded), it is often
desired to assert whether updated code or configuration meets expectations.
Verification is an optional, user-defined process to test the `Freight` in a
given `Stage`. Common examples of verification include:

* Executing containerized integration test scripts
* Querying monitoring tools (e.g. DataDog, Prometheus) and measuring
  application KPIs
* Performing HTTP requests to internal services or systems and interpreting
  responses as success/fail
* Running load generation tests

When a `Stage` with verification is upstream from other `Stage`s, `Freight`
must pass verification there before becoming eligible to be promoted downstream.

## Configuring Verification

A `Stage` can be configured with verification by referencing one or more
`AnalysisTemplates` in its `spec.verification` field. In the following example
the `dev` `Stage` references an `AnalysisTemplate` named `integration-test`,
which executes after any successful `Promotion`:

```yaml
apiVersion: kargo.akuity.io/v1alpha1
kind: Stage
metadata:
  name: dev
  namespace: guestbook
spec:
  # ...
  verification:
    analysisTemplates:
    - name: integration-test
```

In addition to referencing `AnalysisTemplate`s, a `kind` field can be specified
to reference [`ClusterAnalysisTemplate`s](https://argo-rollouts.readthedocs.io/en/stable/features/analysis/#clusteranalysistemplates),
which are cluster-scoped resources that behave similarly to `AnalysisTemplate`s
but are not namespaced:

```yaml
apiVersion: kargo.akuity.io/v1alpha1
kind: Stage
metadata:
  name: dev
  namespace: guestbook
spec:
  # ...
  verification:
    analysisTemplates:
      - name: integration-test
        kind: ClusterAnalysisTemplate
```

## Configuring AnalysisTemplates

An [AnalysisTemplate](../60-reference-docs/50-analysis-templates.md)
defines instructions for how to perform verification. It might include running
a Kubernetes `Job`, querying monitoring tools, interpreting their result,
performing HTTP requests, or any combination of these actions.
`AnalysisTemplate`s reside in the same project namespace as the `Stage` from
which they are referenced. The following simple `AnalysisTemplate` example wil
create a Kubernetes `Job` that runs an alpine container that sleeps for 10
seconds:

```yaml
apiVersion: argoproj.io/v1alpha1
kind: AnalysisTemplate
metadata:
  name: integration-test
  namespace: guestbook
spec:
  metrics:
  - name: integration-test
    provider:
      job:
        spec:
          template:
            spec:
              containers:
              - name: sleep
                image: alpine:latest
                command: [sleep, "10"]
              restartPolicy: Never
          backoffLimit: 1
```

:::warning

An `AnalysisTemplate` can run any container as a Kubernetes `Job`, and that
`Job` may run as any `ServiceAccount` in the project's namespace. Anyone who can
create or update `AnalysisTemplate`s in a project can therefore read every
`Secret` in the project's namespace and act with the permissions of any
`ServiceAccount` there, including `kargo-admin`.

Of the
[pre-defined Kargo roles](../50-security/20-access-controls/index.md#managing-mappings-and-permissions),
only `kargo-admin` has this permission. Grant it in a custom role only to users
you would trust as project admins.

:::

:::info

For further documentation and examples of `AnalysisTemplate`s, refer to the
[`AnalysisTemplate` reference](../60-reference-docs/50-analysis-templates.md).

:::

## How Verification Works

After a successful `Promotion`, a `Stage` enters the `Verifying` phase. Any
`AnalysisTemplate`s which were referenced by the `Stage` are used to spawn
a resource called an `AnalysisRun`, which represents a single execution of
those templates.

When the `AnalysisRun` completes and is `Successful`, the verification is
considered successful and the `Freight` is marked as "verified" in that `Stage`,
which makes it available for promotion to any immediate downstream `Stage`s,
either automatically (with auto-promotion) or manually (via the UI, API, or
CLI). `Freight` which have not passed verification in a `Stage` are blocked
from continuing further downstream.

:::info

It is sometimes desired to skip the verification process entirely (e.g. a
hotfix needs to be fast-tracked to production). Verification (and the entire
Pipeline for that matter) can be bypassed by
[manually approving](./50-working-with-freight.md#manual-approvals) `Freight`
for a specified `Stage`.

:::

While a `Stage` is verifying (i.e. the `AnalysisRun` is not yet completed) no
other `Promotion`s to that `Stage` will run until verification has completed
(either successfully or unsuccessfully). Once verification has completed, the
next queued `Promotion` will run.

## AnalysisRun

An `AnalysisRun` is a resource representing a verification attempt for a
`Freight` + `Stage` pair. `AnalysisRun`s have a lifecycle (e.g. `Running`,
`Successful`, `Failed`) and also record measurements taken during the run.
`AnalysisRun`s appear in the Kargo UI under the <Hlt>Verifications</Hlt> tab
of a `Stage`:

![AnalysisRun in Kargo UI](./img/analysisrun.png)

The following might be an example of an `AnalysisRun` spawned from the
`integration-test` template:

```yaml
apiVersion: argoproj.io/v1alpha1
kind: AnalysisRun
metadata:
  creationTimestamp: 2025-01-28T20:47:50Z
  generation: 3
  labels:
    kargo.akuity.io/freight-collection: 55d452301040a73e9fd05289b1f8ddbec1791222
    kargo.akuity.io/stage: dev
  annotations:
    kargo.akuity.io/promotion: dev.01jjpfgfwkzk18k7cyq61jehf4.319ddec
  name: dev.01jjqaq7qacfn766tcp1nqz2zv.55d4523
  namespace: guestbook
  ownerReferences:
    - apiVersion: kargo.akuity.io/v1alpha1
      blockOwnerDeletion: false
      kind: Freight
      name: 319ddec6bbfbd808d499a0357b027e773aa3707f
      uid: fb0db653-92af-420b-9092-0c7bf9be290e
  resourceVersion: "54013326"
  uid: 8cb745cb-554b-4141-80ee-e0df181cd56e
spec:
  metrics:
  - name: integration-test
    provider:
      job:
        spec:
          template:
            spec:
              containers:
              - name: sleep
                image: alpine:latest
                command: [sleep, "10"]
              restartPolicy: Never
          backoffLimit: 1
status:
  dryRunSummary: {}
  message: Metric "integration-test" assessed Failed due to failed (1) > failureLimit (0)
  metricResults:
    - count: 1
      failed: 1
      measurements:
        - finishedAt: 2025-01-28T20:50:31Z
          metadata:
            job-name: 8cb745cb-554b-4141-80ee-e0df181cd56e.integration-test.1
            job-namespace: guestbook
          phase: Failed
          startedAt: 2025-01-28T20:47:50Z
      name: integration-test
      phase: Failed
  phase: Failed
  runSummary:
    count: 1
    failed: 1
  startedAt: 2025-01-28T20:47:50Z
```

:::info[`AnalysisTemplate` vs `AnalysisRun`]

An `AnalysisTemplate` _defines_ a verification process, while an `AnalysisRun`
tracks the _progress and result_ of an execution of that process.

:::

## Arguments and Metadata

It is also possible to specify additional labels, annotations, and arguments
that should be applied to `AnalysisRun` resources spawned from the referenced
`AnalysisTemplate`:

```yaml
apiVersion: kargo.akuity.io/v1alpha1
kind: Stage
metadata:
  name: test
  namespace: kargo-demo
spec:
  # ...
  verification:
    analysisTemplates:
    - name: kargo-demo
    analysisRunMetadata:
      labels:
        foo: bar
      annotations:
        bat: baz
    args:
    - name: foo
      value: bar
```

The values specified in `args` support
[expressions](../60-reference-docs/40-expressions.md) to dynamically set values
based on the context of the `Freight` being verified.

For example, the following defines an argument `commit` with a value set to the
commit hash that is being verified using the
[`commitFrom` expression function](../60-reference-docs/40-expressions.md#commitfrom):

```yaml
apiVersion: kargo.akuity.io/v1alpha1
kind: Stage
metadata:
  name: test
  namespace: kargo-demo
spec:
  # ...
  verification:
    analysisTemplates:
      - name: kargo-demo
    args:
      - name: commit
        value: ${{ commitFrom("https://github.com/example/repo.git").ID }}
```

:::caution

Kargo promotion processes require expressions to be enclosed within `${{ }}`,
Argo Rollouts `AnalysisTemplate`s require expressions to be enclosed within
`{{ }}` (i.e. without `$`).

Ensure that expressions are enclosed within the correct syntax for the
type of resource you are working with, recognizable by the `apiVersion` and
`kind` fields.

:::

:::caution

If specifying arguments for use in the creation of an `AnalysisRun` via a
`Stage`'s `spec.verification.args` field, each `AnalysisTemplate` referenced in
`spec.verification.analysisTemplates` _must_ declare those arguments in its
own `spec.args` field.

The following example `AnalysisTemplate` complements the example `Stage` shown
above:

```yaml
apiVersion: argoproj.io/v1alpha1
kind: AnalysisTemplate
metadata:
  name: integration-test
  namespace: guestbook
spec:
  args:
  - name: commit
  metrics:
    # ...
```

Failure to declare arguments will cause `AnalysisRun`s (and therefore,
verification) to fail.

Refer directly to the
[Rollouts Docs](https://argo-rollouts.readthedocs.io/en/stable/features/analysis/#analysis-template-arguments)
for further details.

:::

## Reusing Successful AnalysisRuns

When a `Stage` is promoted to `Freight` that has previously been verified in
that `Stage`, Kargo may reuse the existing successful `AnalysisRun` rather than starting a
new one. The verification is recorded as successful immediately in that case.

An existing `AnalysisRun` may be reused when:

- It was created for the same `Stage` and the exact same combination of
  `Freight`. (For `Stage`s that request `Freight` from multiple origins,
  changing any one of them results in a new `AnalysisRun`.)
- It completed `Successful`.
- Re-verification was not explicitly requested.

Re-verification is requested automatically when the `Stage`'s _current_ `Freight` is promoted again, and manually when using [Reverify](./40-working-with-stages.md#reverifying-a-stages-current-freight)
in the UI or `kargo verify stage` in the CLI. As a result, re-promoting the
current `Freight` always starts a new `AnalysisRun`, while promoting back to
older, previously verified `Freight` (including an automatic rollback) does not.

To start a new `AnalysisRun` after every successful `Promotion`, regardless of
earlier results, set `alwaysRerunVerifications` to `true`:

```yaml
apiVersion: kargo.akuity.io/v1alpha1
kind: Stage
metadata:
  name: test
  namespace: kargo-demo
spec:
  # ...
  verification:
    analysisTemplates:
      - name: kargo-demo
    alwaysRerunVerifications: true
```

`alwaysRerunVerifications` defaults to `false`.

## Implicit Argo CD Verification

It is usually desirable for changes to be fully rolled out before performing
any verification. For example, it would be premature to start running tests if
a `Deployment`'s `Pod`s were still starting or not fully transitioned to the
desired version. `Promotion`s that integrate with Argo CD do wait for any sync
operations they initiate to complete, but it is possible for an Argo CD
`Application` to still be `Progressing` even after sync operations have
completed and the `Promotion` process is considered complete.

In order to prevent verification from starting before `Application`s are ready,
Kargo has a built-in understanding of
[Argo CD `Application` health](https://argo-cd.readthedocs.io/en/latest/operator-manual/health/)
and will delay verification until `Application`s have reached a `Healthy` state.

:::note

If a `Stage` references one or more Argo CD `Application`s as part of its
promotion process, but does not explicitly define any verification process,
successful verification is implicitly contingent on the `Application`s reaching
a `Healthy` state.

:::

## Soak Times

In some scenarios, automated testing may be unavailable or insufficient to
ensure confidence before promoting software to critical environments. To
mitigate this, users often resort to letting the release run in a lower
environment for a period of time, monitoring its behavior and stability
before proceeding with promotion. This practice is commonly known as
"soaking" or "baking" the release before it reaches production.

`Stage`s may optionally specify a "soak time" when requesting `Freight` from
upstream `Stage`s. To configure this, a duration can be specified using the
`spec.requestedFreight[].sources.requiredSoakTime` field. Valid durations are expressed
in seconds, minutes or hours (e.g. `180s`, `30m`, `48h`). This duration is the
minimum duration (following a successful promotion), for which the requested
`Freight` must have continuously occupied ("soaked in") in an upstream `Stage`
before becoming available for promotion to this `Stage`. Both automated and
manual promotions are blocked until the soak time requirement is met.

```yaml
apiVersion: kargo.akuity.io/v1alpha1
kind: Stage
metadata:
  name: prod
  namespace: guestbook
spec:
  requestedFreight:
  - origin:
      kind: Warehouse
      name: guestbook
    sources:
      stages:
      - uat
      requiredSoakTime: 1h
 # Omitted for brevity...
```

:::note

Soak time is not technically a verification feature, but is documented alongside
it because both relate to preventing `Freight` from moving downstream until
required conditions have been met. These two features may even be used in
conjunction with one another.

:::

:::info

[Manually approving](./50-working-with-freight.md#manual-approvals) `Freight`
for a `Stage` makes it immediately available to that `Stage` _regardless_ of
whether any required soak time has elapsed.

:::
