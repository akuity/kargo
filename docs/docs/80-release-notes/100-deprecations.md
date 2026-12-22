---
sidebar_label: Deprecations and Breaking Changes
description: A summary of deprecated features and breaking changes
---

# Deprecations and Breaking Changes

As Kargo continues to evolve, features that have outlived their usefulness,
having often been replaced with better alternatives, are sometimes sunset. This
page documents past and pending deprecated features and breaking changes.

## Deprecations

The table below summarizes features that have been deprecated and either removed
or scheduled for removal.

| Feature | Deprecated In | Removed In | Replacement/Notes |
|---------|---------------|------------|-------------------|
| `git-commit` step `author` field | [v1.10.0](./89-v1.10.0.md) | [v1.12.0](./87-v1.12.0.md) | Configure authorship and signing in the `git-clone` step or via `ClusterConfig`. See [git-commit docs](https://docs.kargo.io/user-guide/reference-docs/promotion-steps/git-commit). |
| `git-push` default integration policy (`AlwaysRebase`) | [v1.10.0](./89-v1.10.0.md) | [v1.12.0](./87-v1.12.0.md) | The default `git-push`/`github-push` push integration policy changed from `AlwaysRebase` to `RebaseOrMerge`. Set [`controller.gitClient.pushIntegrationPolicy`](https://docs.kargo.io/operator-guide/advanced-installation/common-configurations#push-integration-policy) explicitly if you rely on unconditional rebase. |
| SSH URLs and SSH private keys for Git repositories | [v1.10.0](./89-v1.10.0.md) | v2.0.0 | Use HTTP(S) URLs with a personal access token, GitHub App, or equivalent. SSH keys cannot authenticate to Git provider APIs, forcing users to maintain two sets of credentials. Creating or updating a `Warehouse` that subscribes to an SSH or SCP-style URL is rejected, and `Secret`s containing only an `sshPrivateKey` are ignored. See [Breaking Changes](#breaking-changes) and [#5858](https://github.com/akuity/kargo/issues/5858) for details. |
| The `createTargetBranch` option in the `git-open-pr` promotion step | [v1.10.0](./89-v1.10.0.md) | [v1.12.0](./87-v1.12.0.md) | The `createTargetBranch` option has been removed as the feature never worked. See [#5847](https://github.com/akuity/kargo/issues/5847) for details. |
| `Warehouse` Git and container image subscriptions' `allowTags` and `ignoreTags` fields | [v1.9.0](./90-v1.9.0.md) | v2.0.0 | Use `allowTagsRegexes` and `ignoreTagsRegexes`. Artifact discovery has failed when either field is set since [v1.11.0](./88-v1.11.0.md). As of v2.0.0, creating a `Warehouse` with either field, or changing the spec of one that still has them, is rejected. Artifact discovery for a `Warehouse` already stored with either field stops failing, but runs without that tag filtering. [Find affected `Warehouse`s](#finding-warehouses-that-use-allowtags-or-ignoretags) before upgrading. |
| The Connect-based (gRPC) API | [v1.9.0](./90-v1.9.0.md) | [v1.12.0](./87-v1.12.0.md) | Replaced by a new, RESTful API. The UI [completed its migration to the REST API in v1.11.0](./88-v1.11.0.md#deprecations), so the legacy API no longer had any first-party consumers. Upgrade the CLI alongside the back end, and migrate any custom integrations to the REST API before upgrading. |
| "global credentials namespace(s)" (`controller.globalCredentials.namespaces`) | [v1.9.0](./90-v1.9.0.md) | [v1.12.0](./87-v1.12.0.md) | Replaced with "shared resources namespace" (`global.sharedResources.namespace`). The automatic migration of `Secret`s has been removed; upgrading to v1.12.0 or later will fail if this setting remains defined. See [release notes](./90-v1.9.0.md#the-secret-shuffle) and [docs](../40-operator-guide/40-security/40-managing-secrets.md#transitioning) for details. |
| "cluster secrets namespace" (`global.clusterSecretsNamespace`) | [v1.9.0](./90-v1.9.0.md) | [v1.12.0](./87-v1.12.0.md) | Replaced with "system resources namespace" (`global.systemResources.namespace`). The automatic migration of `Secret`s has been removed; upgrading to v1.12.0 or later will fail if this setting remains defined. See [release notes](./90-v1.9.0.md#the-secret-shuffle) and [docs](../40-operator-guide/40-security/40-managing-secrets.md#transitioning) for details. |
| `Warehouse`'s container image subscription's `semverConstraint` field | [v1.7.0](./92-v1.7.0.md#new-deprecations) | [v1.9.0](./90-v1.9.0.md) | Users should migrate to using the [`constraint`](https://docs.kargo.io/user-guide/how-to-guides/working-with-warehouses/#image-selection-strategies) field which, accepts the same value but is named to better indicate it can also be used for tag selection (e.g. `latest`) when the image selection strategy is set to `Digest`. |
| `freightMetadata` functions optional second argument for the key name | [v1.8.0](./91-v1.8.0.md#new-deprecations) | [v1.10.0](./89-v1.10.0.md#breaking-changes) | Users should migrate to either dot notation (`freightMetadata(freightName).keyName`) or map access syntax (`freightMetadata(freightName)['key-name']`) to access specific values instead of using the optional second argument. |
| `Project` specification | [v1.5.0](./94-v1.5.0.md#new-deprecations) | [v1.7.0](./92-v1.7.0.md#breaking-changes) | Users should migrate to the dedicated [`ProjectConfig` resource](../50-user-guide/20-how-to-guides/20-working-with-projects.md#project-configuration). This resource kind accepts a `.spec` identitical to the `Project`, but allows for fine-grain permissions. |
| `secrets` object in the Promotion variables | [v1.5.0](./94-v1.5.0.md#new-deprecations) | [v1.7.0](./92-v1.7.0.md#breaking-changes) | Users should migrate to the [`secret()` function](../50-user-guide/60-reference-docs/40-expressions.md#promotion-variables) which resolves Secrets on-demand, reducing overhead. |
| `prNumber` field in `git-open-pr` Promotion Step output | [v1.5.0](./94-v1.5.0.md#new-deprecations) | [v1.7.0](./92-v1.7.0.md#breaking-changes) | Users should migrate to using [the `pr.id`](../50-user-guide/60-reference-docs/30-promotion-steps/git-open-pr.md#output) for referencing pull request IDs. |
| `messageFromSteps` of `git-commit` Promotion Step | [v1.3.0](./96-v1.3.0.md#new-deprecations) | [v1.5.0](./94-v1.5.0.md) | Use the `message` field in combination with expressions. Refer to the [documentation](https://main.docs.kargo.io/user-guide/reference-docs/promotion-steps/git-commit/#composed-commit-message) for more information. |
| Promotion Steps Fields | [v1.1.0](./98-v1.1.0.md#new-and-updated-promotion-steps) | [v1.3.0](./96-v1.3.0.md#breaking-changes) | Several fields in promotion steps, such as `prNumberFromStep` in the `git-wait-for-pr` step, are now deprecated. These fields were originally the only way to reference output from previous promotion steps. With the introduction of expressions, these fields have outlived their purpose, as expressions like `${{ outputs['open-pr'].pr.id }}` present a more flexible and straightforward way to reference the same output. [more info](./98-v1.1.0.md#new-and-updated-promotion-steps) |
| `helm-update-image` step | [v1.1.0](./98-v1.1.0.md#new-and-updated-promotion-steps) | [v1.3.0](./96-v1.3.0.md#breaking-changes) | Use the more flexible `yaml-update` step. [more info](./98-v1.1.0.md#new-and-updated-promotion-steps) |
| Legacy Promotion Mechanisms | v0.9.0 | [v1.0.0](./99-v1.0.0.md#breaking-changes) | Migrate to promotion steps. [more info](./99-v1.0.0.md#breaking-changes) |

### Finding `Warehouse`s that use `allowTags` or `ignoreTags`

Before upgrading to v2.0.0, find any `Warehouse`s whose Git or container image
subscriptions still set `allowTags` or `ignoreTags`:

```shell
kubectl get warehouses -A -o json | jq -r '
  .items[]
  | select(any(.spec.subscriptions[]; (.git // .image // {}) | has("allowTags") or has("ignoreTags")))
  | "\(.metadata.namespace)/\(.metadata.name)"'
```

Migrate each one to `allowTagsRegexes` and `ignoreTagsRegexes`. `allowTags`
was already a regular expression, so it carries over unchanged as the sole
entry in `allowTagsRegexes`. `ignoreTags` matched tags exactly, so escape and
anchor each value when converting it to a regular expression. For example,
`v1.0.0` becomes `^v1\.0\.0$`.

## Breaking Changes

This section summarizes significant changes that create potential for disruption
upon upgrade. __The Kargo team strives to keep changes of this nature to an
absolute minimum.__

| Change | Version | Impact | Migration Path |
|--------|---------|--------|----------------|
| SSH URLs and SSH private keys removed | v2.0.0 | Creating or updating a `Warehouse` that subscribes to an `ssh://` or SCP-style (`git@host:path`) URL is rejected, including refreshing it or changing its labels or annotations. It can still be deleted. Artifact discovery for a `Warehouse` already stored with such a URL fails. Promotion steps that are given such a URL fail. `Secret`s that contain only an `sshPrivateKey` yield no credentials. `argocd-update` no longer treats differently spelled SSH URLs (e.g. with and without `.git`) as the same repository. On clusters older than Kubernetes v1.30, which lack CRD validation ratcheting, status updates for a `Warehouse` whose last discovered artifacts came from an SSH URL may be rejected. | Switch `repoURL`s in `Warehouse`s, promotion steps, and credential `Secret`s to HTTP(S) URLs, and replace `sshPrivateKey` with `username` and `password` (e.g. a personal access token) or GitHub App credentials, before upgrading. |
| `allowTags` and `ignoreTags` subscription fields removed | v2.0.0 | Creating a `Warehouse` that uses these fields, or changing the spec of one that does, is rejected. Artifact discovery for a `Warehouse` already stored with them runs without that tag filtering. | [Find affected `Warehouse`s](#finding-warehouses-that-use-allowtags-or-ignoretags) and migrate them to `allowTagsRegexes` and `ignoreTagsRegexes` before upgrading. |
| Default freight availability strategy changed to `All` | v2.0.0 | A freight request that lists more than one upstream `Stage` and leaves `sources.availabilityStrategy` unset now makes `Freight` available only after it has been verified (and, if applicable, soaked) in _all_ of those `Stage`s, rather than in _any one_ of them. Freight requests with a single upstream `Stage` are unaffected. Promoting `Freight` downstream from a `Stage` is rejected if the `Freight` is not yet available to every `Stage` immediately downstream of it. `Promotion`s created before the upgrade that have not yet run may fail if their `Freight` is not yet available under the new default. | [Find affected `Stage`s](#finding-stages-that-rely-on-the-oneof-default) and set `availabilityStrategy: OneOf` on any freight request that should keep the previous behavior, before upgrading. |
| `kustomize-build` no longer sets the `Kustomization`'s namespace on Helm chart resources | v2.0.0 | Kargo now uses Kustomize v5.8. When a `kustomization.yaml` inflates a Helm chart (`helmCharts` or a `HelmChartInflationGenerator`), its `namespace` field, including one set in an overlay, is no longer applied to resources rendered from the chart. Chart resources keep the namespace their templates give them: none if the templates set no `metadata.namespace`, the chart's own value if they take it from `.Values`, and `.Release.Namespace` if they use that, which can differ from the `namespace` Kustomize used to set, for example in a shared base or a generator file. Promotions still succeed, so a GitOps agent will apply resources without a namespace to its own default namespace. | [Find affected `kustomization.yaml` files](#finding-kustomizations-that-rely-on-namespace-for-helm-charts) and set the namespace on chart resources another way, before upgrading. |
| `helm-template` uses Helm 4 | v2.0.0 | When `kubeVersion` is unset, charts now see the Kubernetes version that matches Kargo's Kubernetes client (v1.37.0 for this release) as `.Capabilities.KubeVersion`, rather than v1.20.0. Charts that render differently by Kubernetes version may produce different manifests, and charts whose `kubeVersion` constraint excludes v1.20.0 now render instead of failing. With `outLayout: helm`, each rendered file now ends with an extra blank line. | Set `kubeVersion` to your cluster's Kubernetes version to keep rendering independent of Kargo's version. |
| `repoCredentials()` returns only a Project's own credentials | v1.12.9 | The `repoCredentials()` expression function no longer returns credentials stored in the shared resources namespace, nor credentials obtained using the Kargo controller's own cloud identity (its own IAM role for ECR, its own service account for GAR, or its workload identity for ACR). It returns `nil` instead, just as it does when no credentials are found. Built-in promotion steps and `Warehouse`s are unaffected and continue to use these credentials. | [Make the credentials the Project's own](#making-credentials-available-to-repocredentials). |
| OCI Helm registries are no longer switched to plain HTTP | v1.12.10 | Kargo no longer switches an OCI Helm registry from HTTPS to plain HTTP because the registry answered in plain HTTP, except for loopback IP addresses and registries listed in `controller.plainHTTPChartRegistries`. Against any other plain-HTTP OCI registry, `Warehouse` chart subscriptions, `helm-update-chart`, and `helm-template` fail, and no credentials are sent. Setting `insecureSkipTLSVerify` on a chart subscription does not permit plain HTTP. The hostname `localhost` does not count as a loopback IP address. | List OCI registries that serve plain HTTP over a trusted network, such as in-cluster registries, in `controller.plainHTTPChartRegistries` as `host[:port]`, or serve them over HTTPS. |
| Global Credential Store Changes | [v1.0.0](./99-v1.0.0.md#breaking-changes) | Affects installations using `controller.globalCredentials.namespaces` | Manually create a `RoleBinding`s to permit controller access to "global" credential namespaces _or_ set `controller.serviceAccount.clusterWideSecretReadingEnabled` to `true` at install time (not recommended). [more info](./99-v1.0.0.md#breaking-changes) |

### Finding `Stage`s that rely on the `OneOf` default

Before upgrading to v2.0.0, find any freight requests that list more than one
upstream `Stage` and leave `availabilityStrategy` unset:

```shell
kubectl get stages -A -o json | jq -r '
  .items[] | . as $s | .spec.requestedFreight[]?
  | select((.sources.direct | not)
      and (.sources.stages | length) > 1
      and ((.sources.availabilityStrategy // "") == ""))
  | "\($s.metadata.namespace)/\($s.metadata.name): \(.origin.name)"'
```

For each one, decide whether `Freight` should become available after being
verified in _any_ of its upstream `Stage`s. If so, set
`availabilityStrategy: OneOf` on that freight request, in Git if the `Stage` is
managed that way. Otherwise, no change is needed.

### Finding kustomizations that rely on `namespace` for Helm charts

Before upgrading to v2.0.0, search the Git repositories that `kustomize-build`
steps read for files that inflate a Helm chart. That covers the `helmCharts`
and legacy `helmChartInflationGenerator` fields of a kustomization, and
`HelmChartInflationGenerator` resources in files listed under `generators`:

```shell
grep -rliE --include='*.yaml' --include='*.yml' --include=Kustomization \
  "helmCharts[\"']?[[:space:]]*:|helmChartInflationGenerator" .
```

When a match is a generator file, look at the kustomization that lists it under
`generators`. For each kustomization that sets `namespace`, or is used by an
overlay that does, add the namespace to the chart's resources with a patch in
that kustomization or overlay, as shown
in [Setting the Namespace of Helm Chart Resources](../50-user-guide/60-reference-docs/30-promotion-steps/kustomize-build.md#setting-the-namespace-of-helm-chart-resources).
A patch works however the chart's templates set the namespace, and a patch in
each overlay gives each overlay its own namespace even when they share a base.

### Making credentials available to `repoCredentials()`

`repoCredentials()` returns only credentials that belong to the Project. Values
of credentials in the shared resources namespace, and credentials obtained using
the controller's own cloud identity, must never be exposed to the users of any
one Project, and anything `repoCredentials()` returns can be written wherever
those users can read it, such as a step's output.

If a Project's promotion process relied on `repoCredentials()` returning such
credentials, make the credentials the Project's own:

* **Credentials stored in the shared resources namespace:** Create the
  credentials in the Project's own namespace instead. Alternatively, an
  operator may restore the old behavior by
  [replicating](../40-operator-guide/40-security/40-managing-secrets.md#replicating-shared-resources-to-project-namespaces)
  the shared `Secret` to every Project namespace with the
  `kargo.akuity.io/replicate-to: "*"` annotation. Do so at your own risk: there
  is then a potential that every Project's users can read the `Secret`'s values.

* **Ambient credentials:** Grant the Project a cloud identity of its own: a
  Project-specific IAM role for ECR, or a Project-specific service account for
  GAR. See
  [Ambient Credentials](../40-operator-guide/40-security/50-ambient-credentials.md).
  ACR has no Project-specific identity, so use credentials stored in the
  Project's own namespace instead.
