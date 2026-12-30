---
sidebar_label: Expressions
description: Learn about expression language support in promotion step configurations
---

# Expression Language Reference

The [steps](15-promotion-templates.md#steps) of a user-defined promotion process
as well as a `Stage`'s
[verification arguments](../20-how-to-guides/60-verification.md#arguments-and-metadata)
may take advantage of expressions in their configuration.
:::info

The documentation on this page assumes a general familiarity with the concepts
of Promotion Templates and Analysis Templates, as well as some knowledge of how
a promotion process is defined as a sequence of discrete steps and how
verification is defined in a `Stage`.

For more information on Promotion Templates, refer to the
[Promotion Templates Reference](15-promotion-templates.md).

For detailed coverage of individual promotion steps, refer to the
[Promotion Steps Reference](30-promotion-steps/index.md).

For information on Analysis Templates, refer to the
[Verification Guide](../20-how-to-guides/60-verification.md) and
[Analysis Templates Reference](50-analysis-templates.md).

:::

## Syntax

All steps in a user-defined promotion processes (i.e. those described by a
[Promotion Template](15-promotion-templates.md) and
[PromotionTasks](20-promotion-tasks.md)) support the use of
an [Expression Language](https://expr-lang.org) as a means of dynamically resolving
values in their configuration at promotion time.

In addition, [`Stage` verification arguments](../20-how-to-guides/60-verification.md#arguments-and-metadata)
may also use expressions to inject dynamic values into the `AnalysisRun` that
is created from an `AnalysisTemplate`.

All expressions must be enclosed within the `${{` and `}}` delimiters. This is
not universally true for all applications of expr-lang. Kargo selected these
specific delimiters to mimic GitHub Actions expression syntax, which many users
will already be familiar with.

Basic example:

```yaml
config:
  message: ${{ "Hello, world!" }}
```

The above example will be evaluated as the following:

```yaml
config:
  message: Hello, world!
```

:::info What if?
If an expression must contain the literal character sequence `}}`, that sequence
can be mistaken as marking the end of the expression, cutting the expression
short, and resulting in an error or, at least, unexpected results.
Inconveniently, the `}}` character sequence is a common one occurring in the
definition of JSON objects or string representations of such an objects.

The following would fail, because the expression would be misidentified as
`{"labels": {"app": "nginx"`, which is not valid JSON:

```yaml
config:
  jsonObject: ${{ {"labels": {"app": "nginx"}} }}
```

As a workaround for the above, a secondary set of delimiters, `${%` and `%}`,
are supported as well. Opt for these delimiters when an expression must contain
the literal character sequence `}}`. Similarly, always opt for `${{` and `}}`
as delimiters when an expression must contain the literal character sequence
`%}`.

```yaml
config:
  jsonData: ${% {"labels": {"app": "nginx"}} %}
```
:::

The
[expr-lang language definition docs](https://expr-lang.org/docs/language-definition)
provide a comprehensive overview of the language's syntax and capabilities, so
this reference will continue to focus only on Kargo-specific extensions and
usage.
:::info

You can test your expressions using the
[expr-lang playground](https://expr-lang.org/playground).

The playground allows you to evaluate expressions against sample data and
see the results in real-time. This is especially useful for debugging and
validating your expressions before using them in your Kargo configuration.

:::

## Structure and Behavior

### Config Blocks

In promotion steps, expressions appear within configuration blocks that can
have nested values. Kargo will evaluate expressions just-in-time as each step
of a promotion process is executed. It will _only_ evaluate expressions within
_values_ of a configuration block and will _not_ evaluate expressions within
keys. Expressions in values are evaluated recursively, so expressions may be
nested any number of levels deep within a configuration block.

```yaml
config:
  nested:
    value: ${{ foo.bar }}
  other: ${{ baz.qux }}
```

### Variables

In promotion step and verification arguments, expressions appear in a flat list
of argument name-value pairs. Each argument has a name and a single value that
can contain an expression. Unlike configuration blocks, these arguments do not
support nested values.

### Validation

Kargo parses configuration blocks _before_ evaluating expressions, so any
configuration containing expressions _must_ be well-formed YAML even prior to
evaluation. Further validation (e.g. for adherence to a step-specific schema) is
performed only _after_ expressions are evaluated.

### Types

Due to the requirement that configuration blocks be well-formed YAML, all fields
containing expressions must be `string`s. Internally, all expressions will also
evaluate to `string`s, however, Kargo will attempt to coerce the results to
other valid JSON types (YAML is a superset of JSON) including `object`, `array`,
`number`, `boolean`, and `null` before concluding that the evaluated expression
should continue to be treated as a `string`.

This behavior should be unsurprising and perhaps even familiar to experienced
YAML users, as YAML parsers behave in the same way. `42`, for example, is
interpreted as a JSON `number` unless it is explicitly quoted (i.e. `"42"`) to
specify that it should be interpreted as a `string`.

Kargo follows the same convention. If the evaluated value of a field is enclosed
in double quotes, Kargo removes those quotes and treats what remains as a
`string`, without attempting to coerce it to any other type.

Kargo's built-in [`quote()`](#quotevalue) function exists to add those quotes.
In practice, this means care should be taken to use it in cases where an
evaluated expression may appear to be a `number` or `boolean`, for instance, but
should be treated as a `string`.

For example:

```yaml
config:
  numField: ${{ 40 + 2 }} # Will be treated as a number
  strField: ${{ quote(40 + 2) }} # Will be treated as a string
```

The above example will be evaluated to the following:

```yaml
config:
  numField: 42
  strField: "42"
```

:::note

Kargo only removes double quotes that enclose the _entire_ evaluated value of a
field. `quote()` should therefore only be used when its result is a field's
entire value. If it is used as part of a larger value, the quotes it adds will
remain visible.

```yaml
config:
  whole: ${{ quote(40 + 2) }} # Evaluates to the string 42
  partial: answer-${{ quote(40 + 2) }} # Evaluates to the string answer-"42"
```

:::

## Pre-Defined Variables

Kargo provides a number of pre-defined variables that are accessible within
expressions. This section enumerates these variables, their structure, and use.
:::info

Expect other useful variables to be added in the future.

:::

### Promotion Variables

| Name | Type | Description |
|------|------|-------------|
| `ctx` | `object` | Contains contextual information about the promotion. See detailed structure below. |
| `outputs` | `object` | A map of output from previous promotion steps indexed by step aliases. |
| `vars` | `object` | A user-defined map of variable names to static values of any type. The map is derived from both the `Stage`'s `spec.vars` field and the `Promotion`'s `spec.promotionTemplate.spec.vars` field, with promotion template variables taking precedence over Stage-level variables for any conflicting names. Variable names must observe standard Go variable-naming rules. Variables values may, themselves, be defined using an expression. `vars` (contains previously defined variables) and `ctx` are available to expressions defining the values of variables, however, `outputs` and `secrets` are not. |
| `task` | `object` | A map containing output from previous steps within the same PromotionTask under the `outputs` field, indexed by step aliases. Only available within `(Cluster)PromotionTask` steps. |

#### Context (`ctx`) Object Structure

The `ctx` object has the following structure:

```console
ctx
├── uiBaseUrl: string         # The base URL of the Kargo UI
├── project: string           # The name of the Project
├── stage: string             # The name of the Stage
├── promotion: string         # The name of the Promotion
├── targetFreight
│   ├── name: string          # The name of the Freight that initiated this Promotion
│   ├── alias: string         # The human-friendly alias of the Freight
│   └── origin
│       └── name: string      # The name of the Warehouse that contains the Freight
└── meta
    ├── promotion
    │   ├── actor: string     # The creator of the Promotion
    │   └── rollback: bool    # Whether this Promotion is a rollback
    └── step
        └── alias: string     # The alias of the current step
```

:::warning
Freight aliases (`ctx.targetFreight.alias`) are mutable — they can be changed
by users at any time after Freight is created. Avoid using an alias anywhere
its value must remain stable, such as in git commit messages, artifact paths,
or any other durable record.
:::

The following example promotion process clones a repository and checks out
two branches to different directories, uses Kustomize with source from one
branch to render some Kubernetes manifests that it commits to the other branch,
and pushes back to the repository. These steps make extensive use of the
pre-defined variables `ctx`, `outputs`, and `vars`.

```yaml
promotionTemplate:
  spec:
    vars:
    - name: gitRepo
      value: https://github.com/example/repo.git
    - name: srcPath
      value: ./src
    - name: outPath
      value: ./out
    - name: targetBranch
      value: stage/${{ ctx.stage }}
    steps:
    - uses: git-clone
      config:
        repoURL: ${{ vars.gitRepo }}
        checkout:
        - fromFreight: true
          path: ${{ vars.srcPath }}
        - branch: ${{ vars.targetBranch }}
          create: true
          path: ${{ vars.outPath }}
    - uses: git-clear
      config:
        path: ${{ vars.outPath }}
    - uses: kustomize-set-image
      as: update-image
      config:
        path: ${{ vars.srcPath }}/base
        images:
        - image: public.ecr.aws/nginx/nginx
    - uses: kustomize-build
      config:
        path: ${{ vars.srcPath }}/stages/${{ ctx.stage }}
        outPath: ${{ vars.outPath }}
    - uses: git-commit
      as: commit
      config:
        path: ${{ vars.outPath }}
        message: ${{ outputs['update-image'].commitMessage }}
    - uses: git-push
      config:
        path: ${{ vars.outPath }}
        targetBranch: ${{ vars.targetBranch }}
    - uses: argocd-update
      config:
        apps:
        - name: example-${{ ctx.stage }}
          sources:
          - repoURL: ${{ vars.gitRepo }}
            desiredRevision: ${{ outputs.commit.commit }}
```
:::info

Since the usage of expressions and pre-defined variables effectively
parameterizes the promotion process, the same promotion process can be reused in
other `Projects` or `Stages` with few, if any, modifications (other than the
definition of the static variables).

:::

### Verification Variables

| Name | Type | Description |
|------|------|-------------|
| `ctx` | `object` | Contains contextual information about the stage. See structure below. |
| `vars` | `object` | A user-defined map of variable names to static values of any type. The map is derived from the `Stage`'s `spec.vars` field. Variable names must observe standard Go variable-naming rules. Stage-level variables can be referenced in verification arguments to pass dynamic values to AnalysisRuns. |

:::note

Verification processes evaluate a `Stage`'s current state and, while frequently
executed immediately following a promotion, are not intrinsically part of the
promotion process itself. Therefore, promotion-level variables (such as those defined
in `spec.promotionTemplate.spec.vars`) and promotion context (like `outputs` from
promotion steps) are not accessible during verification. Only Stage-level variables
and context are available.

:::

#### Context (`ctx`) Object Structure for Verification

The `ctx` object for verification has the following structure:

```console
ctx
├── project: string  # The name of the Project
└── stage: string    # The name of the Stage
```

## Functions

Besides the [built-in functions](https://expr-lang.org/docs/language-definition)
provided by expr-lang itself, Kargo provides a number of additional functions
that can be used within expressions in promotion steps and verification
arguments.

These functions allow you to access Kubernetes resources, manipulate strings,
and retrieve information about the current promotion context, among other things.
They are designed to be used in conjunction with the
[pre-defined variables](#pre-defined-variables) to create dynamic and flexible
promotion processes and verification steps.

### `quote(value)`

The `quote()` function ensures a value is treated as a `string`. It has one
required argument:

- `value` (Required): A value of any type.

This is useful for scenarios where Kargo would otherwise
[treat an evaluated expression as some other type](#types), but you wish to
treat it as a `string` regardless.

- A `string` value is returned unaltered.
- A value of any other type is converted to its JSON representation.

`quote()` should only be used when its result is a field's entire value. Refer
to [Types](#types) for details.

Example:

```yaml
config:
  numField: ${{ 40 + 2 }} # Evaluates to the number 42
  strField: ${{ quote(40 + 2) }} # Evaluates to the string 42
  rawField: ${{ quote("string") }} # Evaluates to the string string
```

### `unsafeQuote(value)`

The `unsafeQuote()` function converts any value to its JSON representation and
ensures the result is treated as a `string`. It has one required argument:

- `value` (Required): A value of any type.

Compared to [`quote()`](#quotevalue), this function is considered "unsafe"
because of what it does to values that are already `string`s. The JSON
representation of a `string` is enclosed in double quotes and may contain escape
sequences. Both will be visible in the result. For non-`string` values, it
behaves the same as `quote()`.

Example:

```yaml
config:
  numField: ${{ 40 + 2 }} # Evaluates to the number 42
  strField: ${{ unsafeQuote(40 + 2) }} # Evaluates to the string 42
  rawField: ${{ unsafeQuote("string") }} # Evaluates to the string "string", with the quotes
```

### `asYAML(value)`

The `asYAML()` function converts any value to a YAML string. It has one required
argument:

- `value` (Required): A value of any type to be converted to YAML.

This is useful with steps such as [`file-write`](./30-promotion-steps/file-write.md)
when an object from a previous step should be rendered into a YAML file.

Example:

```yaml
config:
  contents: ${{ asYAML(outputs['read-config'].appConfig) }}
```

### `asJSON(value)`

The `asJSON()` function converts any value to a pretty-printed JSON string. It
has one required argument:

- `value` (Required): A value of any type to be converted to JSON.

Example:

```yaml
config:
  contents: ${{ asJSON(outputs['read-config'].appConfig) }}
```

### `configMap(name)`

The `configMap()` function returns the `Data` field (a `map[string]string`) of a
Kubernetes `ConfigMap` with the specified name from the `Project`'s namespace.
If no such `ConfigMap` exists, an empty map is returned.

Example:

```yaml
config:
  repoURL: ${{ configMap('my-config').repoURL }}
```

### `sharedConfigMap(name)`

The `sharedConfigMap()` function returns the `Data` field (a
`map[string]string`) of a Kubernetes `ConfigMap` with the specified name from 
the shared resources namespace. If no such `ConfigMap` exists, an empty map is 
returned.

Example:

```yaml
config:
  repoURL: ${{ sharedConfigMap('my-config').repoURL }}
```

### `secret(name)`

The `secret()` function returns the `Data` field of a Kubernetes `Secret` with
the specified name from the `Project`'s namespace decoded into a
`map[string]string`. If no such `Secret` exists, an empty map is returned.

An empty map is also returned for a `Secret` of type
`kubernetes.io/service-account-token`, which is the type of `Secret` that holds
a Kargo API token.

Examples:

```yaml
config:
  headers:
  - name: Authorization
    value: Bearer ${{ secret('slack').token }}
```

### `sharedSecret(name)`

The `sharedSecret()` function returns the `Data` field of a Kubernetes `Secret` 
with the specified name from the shared resources namespace decoded into a
`map[string]string`. If no such `Secret` exists, an empty map is returned.

**By design, this function only works for "generic credentials" (i.e. `Secret`s
labeled with `kargo.akuity.io/cred-type: generic`).**

An empty map is also returned for a `Secret` of type
`kubernetes.io/service-account-token`.

Examples:

```yaml
config:
  headers:
  - name: Authorization
    value: Bearer ${{ sharedSecret('slack').token }}
```

:::note

`sharedSecret()` can only be used to retrieve shared `Secret`s whose 
`kargo.akuity.io/cred-type` label is `generic`.

:::

### `repoCredentials(repoURL, type)`

The `repoCredentials()` function resolves repository credentials by repository
URL and credential type, returning them as an object whose fields are accessed
by name. It takes two required arguments:

- `repoURL` (Required): A string representing the URL of the repository whose
  credentials should be resolved.

- `type` (Required): A string representing the credential type. Must be one of
  `git`, `helm`, or `image`. The type is required because credentials are
  indexed by type, and the same URL may resolve to different credentials
  depending on it.

Unlike `secret()`, which returns the raw `Data` of a `Secret` selected by
_name_, `repoCredentials()` performs a lookup by repository URL through the same
credentials database used by built-in promotion steps like `git-clone`. It
returns the **resolved** credentials — not the raw contents of the underlying
`Secret`. This means it transparently handles credential schemes that yield
narrowly-scoped, short-lived credentials — such as GitHub App installation
tokens or a cloud provider's Project-specific ambient (Pod identity)
credentials — instead of returning the raw material (e.g. an app ID and private
key) from which those credentials are derived.

:::note

`repoCredentials()` returns only the Project's _own_ credentials. Unlike
built-in promotion steps, it never returns:

- Credentials stored in the
  [shared resources namespace](../../40-operator-guide/40-security/40-managing-secrets.md#repository-credentials).
  These can be used by every Project without their values ever being exposed
  to users.

- Short-lived tokens Kargo obtains from ECR, GAR, or ACR using the Kargo
  controller's own cloud identity (see
  [ambient credentials](../../40-operator-guide/40-security/50-ambient-credentials.md)).
  Tokens obtained by assuming a Project-specific IAM role (ECR) or
  impersonating a Project-specific service account (GAR) _are_ returned. For ACR, which has no Project-specific
  identity, nothing is returned.

In either case, `repoCredentials()` returns `nil`, just as it does when no
credentials are found.

Anything this function returns can be written wherever an expression's result
ends up, such as a step's output, where anyone with read access to the
Project's `Promotion`s can see it.

:::

Because the result is normalized, the set of available fields is **fixed** and
does not vary by credential type or provider. The returned object always exposes
all of the following fields:

| Field | Description |
|-------|-------------|
| `Username` | The username identifying the principal. For token-based credentials this is often an inconsequential placeholder. |
| `Password` | The password or token used to authenticate. **API keys and personal access tokens are surfaced here.** |

If no matching credentials are found, `nil` is returned. Optional chaining
(`?.`) and nil-coalescing (`??`) can be used to handle this case gracefully:

```yaml
config:
  headers:
  - name: Authorization
    value: Bearer ${{ repoCredentials('https://github.com/example/repo.git', 'git')?.Password ?? 'anonymous' }}
```

For details on how each field is populated for a given credential type or
provider (e.g. GitHub App, ECR, or basic username/password), see the
[Managing Secrets](../50-security/30-managing-secrets.md#repository-credentials)
page.

Examples:

```yaml
config:
  headers:
  - name: Authorization
    value: Bearer ${{ repoCredentials('https://github.com/example/repo.git', 'git').Password }}
```

:::note

`repoCredentials()` is available wherever Kargo's credentials database is wired:
within `Promotion` step expressions and within a `Stage`'s verification argument
expressions.

:::

### `warehouse(name)`

The `warehouse()` function returns a `FreightOrigin` object representing a
`Warehouse`. It has one required argument:

- `name` (Required): A string representing the name of a `Warehouse` resource
  in the same `Project` as the `Promotion` being executed.

The returned `FreightOrigin` object has the following fields:

| Field | Description |
|-------|-------------|
| `Kind` | The kind of the `FreightOrigin`. Always equals `Warehouse` for this function. |
| `Name` | The name of the `Warehouse` resource. |

The `FreightOrigin` object can be used as an optional argument to the
`commitFrom()`, `imageFrom()`, or `chartFrom()` functions to disambiguate the
desired source of an artifact when necessary. These functions return `nil` when
relevant `Freight` is not found from the `FreightCollection`.
:::info

You can handle `nil` values gracefully in Expr using its
[nil coalescing](https://expr-lang.org/docs/language-definition#nil-coalescing) and
[optional chaining](https://expr-lang.org/docs/language-definition#optional-chaining)
features.

:::

### `freightMetadata(freightName)`

The `freightMetadata()` function retrieves the map of all metadata stored in a
`Freight` resource. It has one required argument:

- `freightName` (Required): The name of the `Freight` resource

Example:

```yaml
config:
  # Access metadata values using dot notation
  category: ${{ freightMetadata(ctx.targetFreight.name).category }}

  # Using nil coalescing (??) to provide default values if metadata is missing
  settings: ${{ freightMetadata(ctx.targetFreight.name)['settings'] ?? "default-settings" }}

  # Using optional chaining (?.) with nil coalescing for nested values
  nested: ${{ freightMetadata(ctx.targetFreight.name)?.config?.settings?.timeoutSeconds ?? 300 }}
```
:::info

You can handle `nil` values gracefully in Expr using its
[nil coalescing](https://expr-lang.org/docs/language-definition#nil-coalescing) and
[optional chaining](https://expr-lang.org/docs/language-definition#optional-chaining)
features.

:::

### `freightStatus(freightName)`

The `freightStatus()` function retrieves the entire `status` object of a
`Freight` resource, including `currentlyIn`, `verifiedIn`, `approvedFor`, and
`metadata`. This is a superset of what `freightMetadata()` exposes, and is
useful when a promotion step needs to make decisions based on fields other
than metadata e.g. checking whether a `Freight` was manually
approved for a `Stage`. It has one required argument:

- `freightName` (Required): The name of the `Freight` resource

Example:

```yaml
  promotionTemplate:
    spec:
      steps:
        - uses: compose-output
          as: freight-status
          config:
            all: ${{ freightStatus(ctx.targetFreight.name) }}
            currentlyIn: ${{ freightStatus(ctx.targetFreight.name).currentlyIn }}
            verifiedIn: ${{ freightStatus(ctx.targetFreight.name).verifiedIn }}
            approvedFor: ${{ freightStatus(ctx.targetFreight.name).approvedFor }}
            metadata: ${{ freightStatus(ctx.targetFreight.name).metadata }}
            wasBypassed: ${{ freightStatus(ctx.targetFreight.name).approvedFor?.prod?.approvedAt != nil }}

        # Automation flows freely when this promotion resulted from normal 
        # verification, but an additional human gate is required when it resulted from a
        # manual "Approve" bypass of this Stage.
        - uses: fail
          if: ${{ freightStatus(ctx.targetFreight.name).approvedFor?.prod?.approvedAt != nil }}
          config:
            message: >-
              Freight ${{ ctx.targetFreight.name }} was promoted to prod via a
              manual approval bypass (approvedFor.prod.approvedAt =
              ${{ freightStatus(ctx.targetFreight.name).approvedFor?.prod?.approvedAt }}).
              This requires additional human review before proceeding.
```
:::info

You can handle `nil` values gracefully in Expr using its
[nil coalescing](https://expr-lang.org/docs/language-definition#nil-coalescing) and
[optional chaining](https://expr-lang.org/docs/language-definition#optional-chaining)
features.

:::

### `stageMetadata(stageName)`

The `stageMetadata()` function retrieves metadata stored in a `Stage` resource. It
has one required argument:

- `stageName` (Required): The name of the `Stage` resource

This returns a map containing all metadata key/value pairs stored in the `Stage`
resource.

Example:

```yaml
config:
  # Access metadata values using ['key-name'] syntax
  region: ${{ stageMetadata(ctx.stage)['aws-region'] }}

  # Using nil coalescing (??) to provide default values if metadata is missing
  tier: ${{ stageMetadata(ctx.stage)['tier'] ?? "default-tier" }}

  # Using optional chaining (?.) with nil coalescing for nested values
  nested: ${{ stageMetadata(ctx.stage)?.config?.settings?.timeoutSeconds ?? 300 }}
```
:::info

You can handle `nil` values gracefully in Expr using its
[nil coalescing](https://expr-lang.org/docs/language-definition#nil-coalescing) and
[optional chaining](https://expr-lang.org/docs/language-definition#optional-chaining)
features.

:::

### `commitFrom()`

The signature and return value of the `commitFrom()` function vary slightly
with the context in which it's used.

In the context of an optional expression evaluated to determine whether criteria
have been met for automatic creation of a `Freight` resource following a
`Warehouse`'s artifact discovery process, the function signature is:

`commitFrom(repoURL)`

It has one required argument:

- `repoURL` (Required): The URL of a Git repository.

The returned `DiscoveredCommit` object has the following fields:

| Field | Description |
|-------|-------------|
| `ID`      | The ID of the Git commit. |
| `Branch`  | Branch is the branch in which the commit was found. This field is optional, and populated based on the CommitSelectionStrategy of the GitSubscription. |
| `Tag`     | Tag is the tag that resolved to this commit. This field is optional, and populated based on the CommitSelectionStrategy of the GitSubscription. |
| `Subject` | The first line of the commit message. |
| `Author` | Author is the author of the commit. |
| `Committer` | Committer is the person who committed the commit. |
| `CreatorDate` | The creation date of the commit as specified by the commit. |

Example:

```yaml
spec:
  freightCreationPolicy: Automatic
  subscriptions:
  - git:
      repoURL: https://github.com/example/frontend.git
  - git:
      repoURL: https://github.com/example/backend.git
  freightCreationCriteria:
    expression: |
      commitFrom('https://github.com/example/frontend.git').Tag == commitFrom('https://github.com/example/backend.git').Tag
```

In all other contexts, such as promotion and verification processes, the
function signature is:

`commitFrom(repoURL, [freightOrigin])`

It has one required and one optional argument:

- `repoURL` (Required): The URL of a Git repository.
- `freightOrigin` (Optional): A `FreightOrigin` object (obtained from
  [`warehouse()`](#warehousename)) to specify which `Warehouse` should provide
  the commit information.

The returned `GitCommit` object has the following fields:

| Field | Description |
|-------|-------------|
| `RepoURL` | The URL of the Git repository the commit originates from. |
| `ID`      | The ID of the Git commit. |
| `Branch`  | The branch of the repository where this commit was found. Only present if the `Warehouse`'s Git subscription is configured to track branches. |
| `Tag`     | The tag of the repository where this commit was found. Only present if the `Warehouse`'s Git subscription is configured to track tags. |
| `Message` | The first line of the commit message (up to 80 characters). |
| `Author` | The name and email address of the commit author. |
| `Committer` | The name and email address of the committer. |

The optional `freightOrigin` argument should be used when a `Stage` requests
`Freight` from multiple origins (`Warehouse`s) and more than one can provide a
`GitCommit` object from the specified repository.

If a commit is not found from the `FreightCollection`, returns `nil`.

Examples:

```yaml
config:
  commitID: ${{ commitFrom("https://github.com/example/repo.git").ID }}
```

```yaml
config:
  commitID: ${{ commitFrom("https://github.com/example/repo.git", warehouse("my-warehouse")).ID }}
```

### `imageFrom()`

The signature of the `imageFrom()` function varies slightly with the context in
which it's used.

In the context of an optional expression evaluated to determine whether criteria
have been met for automatic creation of a `Freight` resource following a
`Warehouse`'s artifact discovery process, the function signature is:

`imageFrom(repoURL)`

It has one required argument:

- `repoURL` (Required): The URL of an image repository.

The returned `Image` object has the following fields:

| Field | Description |
|-------|-------------|
| `RepoURL` | The URL of the container image repository the image originates from. |
| `Tag` | The tag of the image. |
| `Digest` | The digest of the image. |
| `Annotations` | A map of [annotations](https://specs.opencontainers.org/image-spec/annotations/) discovered for the image. |

Example:

```yaml
spec:
  freightCreationPolicy: Automatic
  subscriptions:
  - image:
      repoURL: ghcr.io/example/frontend
  - image:
      repoURL: ghcr.io/example/backend
  freightCreationCriteria:
    expression: |
      imageFrom('ghcr.io/example/frontend.git').Tag == imageFrom('ghcr.io/example/backend.git').Tag
```
:::info

The returned `Image` object is the same in all contexts.

:::

In all other contexts, such as promotion and verification processes, the
function signature is:

`imageFrom(repoURL, [freightOrigin])`

It has one required and one optional argument:

- `repoURL` (Required): The URL of a container image repository.
- `freightOrigin` (Optional): A `FreightOrigin` object (obtained from
  [`warehouse()`](#warehousename)) to specify which `Warehouse` should provide
  the image information.

If an image is not found from the `FreightCollection`, returns `nil`.

Examples:

```yaml
config:
  imageTag: ${{ imageFrom("public.ecr.aws/nginx/nginx").Tag }}
```

```yaml
config:
  imageTag: ${{ imageFrom("public.ecr.aws/nginx/nginx", warehouse("my-warehouse")).Tag }}
```

### `chartFrom()`

The signature of the `chartFrom()` function varies slightly with the context in
which it's used.

In the context of an optional expression evaluated to determine whether criteria
have been met for automatic creation of a `Freight` resource following a
`Warehouse`'s artifact discovery process, the function signature is:

`chartFrom(repoURL, [chartName])`

It has one required and one optional argument:

- `repoURL` (Required): The URL of a Helm chart repository.
- `chartName` (Optional): The name of the chart (required for HTTP/S
  repositories, not needed for OCI registries).

The `chartFrom()` function returns a corresponding `Chart` object.

| Field | Description |
|-------|-------------|
| `RepoURL` | The URL of the Helm chart repository the chart originates from. For HTTP/S repositories, this is the URL of the repository. For OCI repositories, this is the URL of the container image repository including the chart's name. |
| `Name` | The name of the Helm chart. Only present for HTTP/S repositories. |
| `Version` | The version of the Helm chart. |

Example:

```yaml
spec:
  freightCreationPolicy: Automatic
  subscriptions:
  - chart:
      repoURL: oci://example.com/my-chart
  - chart:
      repoURL: oci://example.com/my-other-chart
  freightCreationCriteria:
    expression: |
      chartFrom('oci://example.com/my-chart').Version == chartFrom('oci://example.com/my-other-chart').Version
```
:::info

The returned `Chart` object is the same in all contexts.

:::

In all other contexts, such as promotion and verification processes, the
function signature is:

`chartFrom(repoURL, [chartName], [freightOrigin])`

It has one required and two optional arguments:

- `repoURL` (Required): The URL of a Helm chart repository.
- `chartName` (Optional): The name of the chart (required for HTTP/S
  repositories, not needed for OCI registries).
- `freightOrigin` (Optional): A `FreightOrigin` object (obtained from
  [`warehouse()`](#warehousename)) to specify which `Warehouse` should provide
  the chart information.

For Helm charts stored in OCI registries, the URL should be the full path to
the repository within that registry.

For Helm charts stored in classic (HTTP/S) repositories, which can store
multiple different charts within a single repository, the `chartName` argument
must be provided to specify the name of the chart within the repository.

The optional `freightOrigin` argument should be used when a `Stage` requests
`Freight` from multiple origins (`Warehouse`s) and more than one can provide a
`Chart` object from the specified repository.

If a chart is not found from the `FreightCollection`, returns `nil`.

Examples:

```yaml
# OCI registry
config:
  chartVersion: ${{ chartFrom("oci://example.com/my-chart").Version }}
```

```yaml
# OCI registry with specific warehouse
config:
  chartVersion: ${{ chartFrom("oci://example.com/my-chart", warehouse("my-warehouse")).Version }}
```

```yaml
# HTTP/S repository
config:
  chartVersion: ${{ chartFrom("https://example.com/charts", "my-chart").Version }}
```

```yaml
# HTTP/S repository with specific warehouse
config:
  chartVersion: ${{ chartFrom("https://example.com/charts", "my-chart", warehouse("my-warehouse")).Version }}
```

### `success()`

The `success()` function checks the status of all preceding steps and returns
true if none of them have failed or errored and false otherwise.

Examples:

```yaml
config:
  wasSuccessful: ${{ success() }}
```

### `failure()`

The `failure()` function checks the status of all preceding steps and returns
true if any of them have failed or errored and false otherwise.

Examples:

```yaml
config:
  wasFailure: ${{ failure() }}
```

### `always()`

The `always()` function unconditionally returns true.

Examples:

```yaml
config:
  alwaysTrue: ${{ always() }}
```

### `status(stepAlias)`

The `status(stepAlias)` function retrieves the status of a specific step by its
alias within the current promotion context; returning its value as a string.

Examples:

```yaml
config:
  status: ${{ status("my-step-alias") }}
```

### `semverParse(version)`

The `semverParse()` function parses a semantic version string and returns a
struct that provides access to its individual components through method calls.
This is useful for scenarios where you need to inspect or manipulate specific
version components, such as bumping the major, minor, or patch version.

The returned struct provides the following methods:

| Method | Return Type | Description |
|--------|-------------|-------------|
| `Major()` | `number` | Returns the major version component. |
| `Minor()` | `number` | Returns the minor version component. |
| `Patch()` | `number` | Returns the patch version component. |
| `Prerelease()` | `string` | Returns the prerelease identifier (empty string if none). |
| `Metadata()` | `string` | Returns the build metadata (empty string if none). |
| `IncMajor()` | `Version` | Returns a new version with the major version incremented and minor/patch reset to 0. |
| `IncMinor()` | `Version` | Returns a new version with the minor version incremented and patch reset to 0. |
| `IncPatch()` | `Version` | Returns a new version with the patch version incremented. |
| `String()` | `string` | Returns the full version string. |
:::info

The function uses the [Semantic Versioning](https://semver.org/) specification
to parse versions. It supports versions with or without the `v` prefix, as well
as prerelease and build metadata components.

:::

Example:

```yaml
# Read current chart version from Chart.yaml

- uses: yaml-parse
  as: read-version
  config:
    path: ./src/Chart.yaml
    outputs:
    - name: currentVersion
      fromExpression: version

# Update Chart.yaml with bumped minor version

- uses: yaml-update
  config:
    path: ./src/Chart.yaml
    updates:
    - key: version
      value: ${{ semverParse(task.outputs['read-version'].currentVersion).IncMinor().String() }}
```

### `semverDiff(version1, version2)`

The `semverDiff()` function compares two semantic version strings and returns
a string indicating the magnitude of difference between them. Possible return
values include, and are limited to:

| Return Value | Description |
|--------------|-------------|
| `Major` | The major version components differ. |
| `Minor` | The minor version components differ (major versions are the same). |
| `Patch` | The patch version components differ (major and minor versions are the same). |
| `Metadata` | Only the build metadata differs (major, minor, and patch versions are the same). |
| `None` | The versions are identical. |
| `Incomparable` | One or both arguments are not valid semantic versions. |
:::info

The function uses the [Semantic Versioning](https://semver.org/) specification
to parse and compare versions. It supports versions with or without the `v`
prefix, as well as prerelease and build metadata components.

:::

Example:

```yaml
# Open a pull request for major version changes of an image; push directly
# otherwise...

# Presume steps not shown have read and updated the version number of the image
# referenced by some manifest.

- uses: git-push
  as: direct-push
  if: ${{ semverDiff(imageFrom(vars.imageRepo).Tag, outputs['read-version'].currentVersion) != 'Major' }}
  config:
    repoURL: ${{ vars.gitRepo }}
    targetBranch: stage/${{ ctx.stage }}
    message: ${{ semverDiff(imageFrom(vars.imageRepo).Tag, outputs['read-version'].currentVersion) }} update of ${{ vars.imageRepo }}

- uses: git-push
  as: indirect-push
  if: ${{ semverDiff(imageFrom(vars.imageRepo).Tag, outputs['read-version'].currentVersion) == 'Major' }}
  config:
    repoURL: ${{ vars.gitRepo }}
    generateTargetBranch: true
    message: Major update of ${{ vars.imageRepo }}

- uses: git-open-pr
  if: ${{ semverDiff(imageFrom(vars.imageRepo).Tag, outputs['read-version'].currentVersion) == 'Major' }}
  config:
    repoURL: https://github.com/example/config-repo.git
    sourceBranch: ${{ outputs['indirect-push'].branch }}
    targetBranch: stage/${{ ctx.stage }}
    title: Major update of ${{ vars.imageRepo }}
    labels:
    - breaking-change
    - needs-review
```
