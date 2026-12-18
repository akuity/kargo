---
sidebar_label: API Tokens
---

# API Tokens

API tokens enable programmatic access to Kargo APIs without requiring users to
share short-lived credentials with non-human agents, such as CI processes.

:::info[Not what you were looking for?]

If you're looking to manage and use API tokens associated with built-in,
system-level roles refer to the
[Operator Guide's API Tokens](../../40-operator-guide/40-security/35-api-tokens.md)
documentation.

:::

Kargo API tokens are associated directly with Kargo roles. Project admins, or
others with [sufficient permissions](#permissions), are able to create and
delete roles as well as create and delete API tokens associated with those
roles.

:::caution[Implementation Detail]

"Kargo roles," including built-in, system level ones are actually abstractions
over trios of Kubernetes `ServiceAccount`, `ClusterRole`, and
`ClusterRoleBinding` resources. Throughout this document, the term "role" refers
to this abstraction.

:::

To learn more about managing Project-level roles, refer to the
[Access Controls](./20-access-controls/index.md) documentation.

## Permissions

Managing API tokens requires permissions on `apitokens` in the
`kargo.akuity.io` API group:

| To do this | You need this verb on `apitokens` |
|------------|-----------------------------------|
| Create a token | `create` |
| List tokens | `list` |
| View a token | `get` |
| Delete a token | `delete` |

The `kargo-admin` Kargo role has all four. No other pre-defined Kargo role has
any of them.

Creating a token has one more requirement. A token grants whoever holds it
every permission of the Kargo role it is associated with, so Kargo permits you
to create a token for a Kargo role only if you hold every one of that Kargo
role's permissions yourself.

:::note

Kargo cannot make that comparison for a Kargo role whose `ServiceAccount` is
bound to a `Role` or `ClusterRole` with a rule that applies to every resource
type (`resources: ["*"]`), because what such a rule permits cannot be listed.
Kargo refuses to create a token for such a Kargo role, whoever asks.

Kargo never writes a rule like that itself. If you have bound one to a Kargo
role's `ServiceAccount`, replace it with rules that name the resource types
they apply to.

:::

:::info

`apitokens` is not a resource type that Kubernetes knows about. It exists only
so that permission to manage API tokens can be granted on its own. Permissions
on `Secret`s have no bearing on API tokens, even though Kubernetes stores each
token in a `Secret`.

For the same reason, `kargo apply`, `kargo create`, and `kargo delete` refuse
the manifest of a `Secret` of type `kubernetes.io/service-account-token`. Use
the commands described on this page to manage tokens.

:::

### Permitting Other Kargo Roles to Manage Tokens

The UI and the `kargo grant` command do not offer `apitokens` as a resource
type. To permit a Kargo role other than `kargo-admin` to manage tokens,
[manage that Kargo role declaratively](./20-access-controls/index.md#managing-kargo-roles-declaratively)
and add a rule like the following to its `Role`:

```yaml
- apiGroups:
  - kargo.akuity.io
  resources:
  - apitokens
  verbs:
  - create
  - delete
  - get
  - list
```

As with any other permission, you can only grant this one if you hold it
yourself.

A Kargo role that creates tokens must also be permitted to view the Kargo
roles of the Project, as every pre-defined Kargo role is.

### Tokens and the Kubernetes API

:::warning

A Kargo API token is a Kubernetes `ServiceAccount` token. It is accepted by the
Kubernetes API server of the cluster that hosts the Kargo control plane as well
as by the Kargo API server.

The Kargo API never reveals the value of a `Secret` or of an existing API
token. The Kubernetes API does. Anyone who holds a token for a Kargo role that
can read `Secret`s can therefore use `kubectl` to read every `Secret` in the
Project, including every other API token in it.

Only give a token for a Kargo role that can read `Secret`s to someone you would
trust with all the permissions of a Project admin. A token very rarely needs
that permission: used with the Kargo API, as tokens are intended to be, it
would retrieve only redacted values.

:::

## Creating Tokens

To generate a new token associated with a Project-level role:

```shell
kargo create token --project my-project --role my-role my-role-token
```

```shell
Token created successfully!

IMPORTANT: Save this token securely. It will not be shown again.

Token: eyJhbGciOiJSUzI1NiIsImtpZCI6IjdwQ0...
```

:::danger

The token value is displayed only once during creation. Do not lose it!

If you lose the token value, you must delete the token and create a new one _or_
the existing token's value can be retrieved by a user with sufficient permission
using `kubectl` instead of the `kargo` CLI.

:::

List all tokens associated with a specific role:

```shell
kargo get tokens --project my-project
```

```shell
NAME            ROLE      KARGO MANAGED   AGE
my-role-token   my-role   true            5m
```

List tokens associated with a specific role:

```shell
kargo get tokens --project my-project --role my-role
```

Retrieve details about a specific token (note that the token value will be
redacted):

```shell
kargo get token --project my-project my-role-token -o yaml
```

## Using Tokens

API tokens can be used with many Kargo or Kubernetes clients. This includes
tools like `kubectl` as well as any programming language client library for
Kubernetes or Kargo.

To use a token with the `kargo` CLI, set the `KARGO_API_ADDRESS` and
`KARGO_API_TOKEN` environment variables:

```shell
export KARGO_API_ADDRESS=https://kargo.example.com
export KARGO_API_TOKEN=<token>
```

:::note

The CLI uses these environment variables only when both `KARGO_API_ADDRESS` and
`KARGO_API_TOKEN` are set. Otherwise, it ignores them and uses the
configuration saved by `kargo login`.

:::

To skip TLS certificate verification, also set
`KARGO_INSECURE_SKIP_TLS_VERIFY` to `true`. A setting saved by
`kargo login --insecure-skip-tls-verify` does not apply while the CLI is using
these environment variables.

:::warning

Skipping TLS certificate verification is a security risk and should only be
done in development environments.

:::

## Auditing Tokens

Anything done with a token is attributed to the role it belongs to. Promotions
created with a token, and the Events Kargo emits about them, name the actor as
`kubernetes:system:serviceaccount:<project>:<role>`, and the API server's
request log names the same actor on every request the token makes.

To find out who minted a token, look at its `kargo.akuity.io/create-actor`
annotation:

```shell
kargo get token --project my-project my-role-token -o yaml
```

## Deleting Tokens

To delete a token when it's no longer needed or to rotate credentials:

```shell
kargo delete token --project my-project my-role-token
```

```shell
token.kargo.akuity.io/my-role-token deleted
```

Verify the token has been deleted:

```shell
kargo get tokens --project my-project
```
