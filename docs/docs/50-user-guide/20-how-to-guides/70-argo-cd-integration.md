---
description: Learn how to integrate Kargo Stages with Argo CD Applications.
sidebar_label: Argo CD Integration
---

# Argo CD Integration

Argo CD excels at syncing Kubernetes clusters to desired state stored in
a Git repository, but lacks any concept of a "promotion", i.e. updating
the desired state of some application instance to reflect the validated
state of some other application instance. Kargo was created to orchestrate
such processes. Because such orchestration naturally entails some direct
and indirect integration with Argo CD, this page details certain key
elements of the interactions between the two systems.

## Updating Argo CD Applications

In the course of orchestrating the transition of an application instance
from one state to another, it is common for Kargo to updated Argo CD
`Application` resources in some way. Such updates are enabled through the
use of the
[`argocd-update` promotion step](../60-reference-docs/30-promotion-steps/argocd-update.md).
Often, these updates entail little more than modifying an `Application`'s 
`operation` field to force the `Application` to be synced to recently
updated desired state.

```yaml
steps:
- uses: argocd-update
  config:
    apps:
    - name: my-app
      sources:
      - repoURL: https://github.com/example/repo.git
        desiredRevision: <commit-hash>
```

:::info

For in-depth information on the usage of the `argocd-update` step, see the
[examples](../60-reference-docs/30-promotion-steps/argocd-update.md#examples).

:::

### Authorizing Updates

Performing updates of any kind to an `Application` resource naturally
requires Kargo to be _authorized_ to do so. Kargo controllers have the
requisite RBAC permissions to perform such updates, but being a
multi-tenant system, Kargo must also understand, internally, when it
is acceptable to utilize those broad permissions to update a specific 
`Application` resource _on behalf of_ a given `Stage`.

To enable Kargo controllers to update an Argo CD `Application` on behalf of
a given `Stage`, that `Application` must be explicitly annotated as follows:

```yaml
kargo.akuity.io/authorized-stage: "<kargo-project-name>:<stage-name>"
```

Because an annotation such as the one above could only be added to
an `Application` by a user who, themselves, is authorized to update
that `Application`, Kargo interprets the presence of such an annotation
as delegation of that user's authority to do so.

In the following example, an `Application` has been annotated to
authorize Kargo to update it on behalf of a `Stage` named `test`
in the `kargo-demo` `Project`:

```yaml
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: kargo-demo-test
  namespace: argocd
  annotations:
    kargo.akuity.io/authorized-stage: kargo-demo:test
spec:
  # Application Specifications
```

To authorize more than one `Stage` to manage the same `Application`,
specify a comma-separated list of `<project>:<stage>` entries. This is
useful when, for example, several `Stage`s each manage a distinct artifact
within a single `Application`:

```yaml
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: kargo-demo-test
  namespace: argocd
  annotations:
    kargo.akuity.io/authorized-stage: kargo-demo:test-frontend,kargo-demo:test-backend
spec:
  # Application Specifications
```

:::note

When multiple `Stage`s manage the same `Application`, take care that they do
not disagree about its desired state. If two `Stage`s sync the `Application` to
conflicting revisions, at least one of them will perpetually observe the
`Application` as out of sync.

:::

## Health Checks

When a `Promotion` uses an `argocd-update` step to update an `Application`, a
[health check](../60-reference-docs/30-promotion-steps/argocd-update.md#health-checks)
is registered for the `Stage` that the `Promotion` is targeting. This health
check is used to continuously monitor the
[health of the `Application`](https://argo-cd.readthedocs.io/en/stable/operator-manual/health/)
that was updated by the `argocd-update` step as part of the `Stage` health.

:::info

It is important to note that `Stage` health is not determined solely by the
health of the `Application`(s) that the `Stage` is managing. The health of the
`Stage` is determined by the health of all `Application` resources that the
`Stage` is managing, _as well as_ any other indicators of health that are
part of the `Stage`'s definition. For example, a `Stage` may be considered
unhealthy if the latest `Promotion` to that `Stage` failed.

:::

## Comparing Promoted and Live State

A successful `Promotion` means the desired state was committed and the
`Application` synced to it. It does not mean the cluster still matches it: a
manual `kubectl edit`, a hotfix applied directly to the cluster, or a resource
that failed to sync can all leave the live state different from what was
promoted.

When the <hlt>Live Diff</hlt> tab of a `Stage` is opened, Kargo compares,
for every `Application` that the `Stage`'s last `Promotion` updated using an
`argocd-update` step:

- The desired state: the manifests found in the `Application`'s Git source at
  the revision that was promoted. The source must contain plain (rendered)
  manifests, as it does for `Stage`s that render manifests to a branch, like
  those in the [Quickstart](../../20-quickstart/index.md).

- The live state: the same resources, as they exist in the cluster.

The tab summarizes how many resources differ and shows, for each one, a
side-by-side diff. Each resource is reported as one of:

- `Synced`: every field set by the desired state has the same value in the
  cluster.
- `Drifted`: at least one such field differs, or fields were added in the
  cluster.
- `Missing`: the resource does not exist in the cluster.

Only the fields that the desired state sets are compared, so fields that the
cluster fills in (such as `status` or defaulted fields) are not reported as
drift. Fields that were added in the cluster directly (for example with
`kubectl edit` or `kubectl set env`) are reported too: Kargo recognizes them
from the resource's
[managed fields](https://kubernetes.io/docs/reference/using-api/server-side-apply/#field-management),
as fields owned by a manager other than Argo CD.

Kargo only shows the live state of resources that the `Application` tracks
(Argo CD marks them with its tracking annotation or label). A resource that the
desired state names but the `Application` does not track, such as one in
another namespace, is listed as not compared, without revealing whether it
exists. A resource that does not exist is reported as `Missing` only if it
belongs in the `Application`'s destination namespace.

The values of `Secret`s are never shown, nor are their annotations. They are
replaced with placeholders that only indicate whether the desired and live
values match.

Nothing is compared if the `Stage`'s last `Promotion` did not succeed, since
it may not have updated every `Application`. The tab then says so, and a
successful `Promotion` makes the comparison possible again. If the last
`Promotion` recorded no revision for one of an `Application`'s sources, that
source is compared at the revision the `Application` currently syncs to, and
the tab marks it as such.

The same comparison appears when promoting. Before a promotion is confirmed,
the <hlt>Promote</hlt> drawer notes whether the target `Stage` still matches
its current Freight and, if it has drifted, how many resources differ. Since a
promotion syncs the `Application`s again, changes made in the cluster to fields
set in Git would be overwritten. Seeing them first leaves the chance to carry
deliberate changes, such as a hotfix, over to Git. The drawer's
<hlt>Live Diff</hlt> tab shows the differences in full.

:::note

This feature is disabled by default. An operator can enable it by setting
`api.liveDiff.enabled` to `true` when installing Kargo's Helm chart. Doing so
grants Kargo's API server read access to Argo CD `Application`s and to all
resources in the cluster. Kargo only reads resources on behalf of users who can
view the `Stage`, and only for `Application`s that
[authorize](#authorizing-updates) that `Stage`.

Currently, only `Application`s whose destination is the cluster that Argo CD
runs in (`in-cluster`) are supported. Helm charts, unrendered Kustomizations,
plugins, and directory options (`recurse`, `include`, `exclude` and `jsonnet`)
are not supported, and neither are `Stage`s with targets. Git repositories are
read without credentials.

:::
