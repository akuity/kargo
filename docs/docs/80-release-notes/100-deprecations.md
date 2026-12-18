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
| SSH URLs and SSH private keys for Git repositories | v1.10.0 | Scheduled for v1.13.0 | Use HTTPS URLs with a personal access token or equivalent. SSH keys cannot authenticate to git provider APIs, forcing users to maintain two sets of credentials. See [#5858](https://github.com/akuity/kargo/issues/5858) for details. |
| The `createTargetBranch` option in the `git-open-pr` promotion step | [v1.10.0](./89-v1.10.0.md) | [v1.12.0](./87-v1.12.0.md) | The `createTargetBranch` option has been removed as the feature never worked. See [#5847](https://github.com/akuity/kargo/issues/5847) for details. |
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

## Breaking Changes

This section summarizes significant changes that create potential for disruption
upon upgrade. __The Kargo team strives to keep changes of this nature to an
absolute minimum.__

| Change | Version | Impact | Migration Path |
|--------|---------|--------|----------------|
| `repoCredentials()` returns only a Project's own credentials | v1.12.9 | The `repoCredentials()` expression function no longer returns credentials stored in the shared resources namespace, nor credentials obtained using the Kargo controller's own cloud identity (its own IAM role for ECR, its own service account for GAR, or its workload identity for ACR). It returns `nil` instead, just as it does when no credentials are found. Built-in promotion steps and `Warehouse`s are unaffected and continue to use these credentials. | [Make the credentials the Project's own](#making-credentials-available-to-repocredentials). |
| OCI Helm registries are no longer switched to plain HTTP | v1.12.10 | Kargo no longer switches an OCI Helm registry from HTTPS to plain HTTP because the registry answered in plain HTTP, except for loopback IP addresses and registries listed in `controller.plainHTTPChartRegistries`. Against any other plain-HTTP OCI registry, `Warehouse` chart subscriptions, `helm-update-chart`, and `helm-template` fail, and no credentials are sent. Setting `insecureSkipTLSVerify` on a chart subscription does not permit plain HTTP. The hostname `localhost` does not count as a loopback IP address. | List OCI registries that serve plain HTTP over a trusted network, such as in-cluster registries, in `controller.plainHTTPChartRegistries` as `host[:port]`, or serve them over HTTPS. |
| Global Credential Store Changes | [v1.0.0](./99-v1.0.0.md#breaking-changes) | Affects installations using `controller.globalCredentials.namespaces` | Manually create a `RoleBinding`s to permit controller access to "global" credential namespaces _or_ set `controller.serviceAccount.clusterWideSecretReadingEnabled` to `true` at install time (not recommended). [more info](./99-v1.0.0.md#breaking-changes) |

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
