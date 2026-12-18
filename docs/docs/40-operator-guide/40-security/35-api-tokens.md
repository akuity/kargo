---
sidebar_label: API Tokens
---

# API Tokens

API tokens enable programmatic access to Kargo APIs without requiring users to
share short-lived credentials with non-human agents, such as CI processes.

:::info[Not what you were looking for?]

If you're a Project admin looking to create and manage API tokens within
your Projects, you may find some value in this document, but most of what you
need to know can be found in the
[User Guide's API Tokens](../../50-user-guide/50-security/25-api-tokens.md)
documentation.

:::

Kargo API tokens are associated directly with Kargo roles. Kargo comes with
several built-in, system-level roles in the namespace where Kargo is installed
(typically `kargo`). These roles provide different levels of system-wide access.

:::caution[Implementation Detail]

"Kargo roles," including built-in, system level ones are actually abstractions
over trios of Kubernetes `ServiceAccount`, `ClusterRole`, and
`ClusterRoleBinding` resources. Throughout this document, the term "role" refers
to this abstraction.

:::

To learn more about built-in, system-level roles, refer to the
[Access Controls](./30-access-controls.md) documentation.

## Permissions

Managing system-level API tokens requires permissions on `apitokens` in the
`kargo.akuity.io` API group, in the namespace where Kargo is installed: `create`
to create a token, `list` to list tokens, `get` to view one, and `delete` to
delete one. Permissions on `Secret`s have no bearing on API tokens.

The built-in `kargo-admin` system role has all four of these permissions, and
has them cluster-wide, so a system admin can also manage the API tokens of every
Project. No other built-in system role has any of them.

A token grants whoever holds it every permission of the role it is associated
with, so Kargo permits you to create a token for a role only if you hold every
one of that role's permissions yourself.

For more about these permissions, including how to grant them to other roles
within a Project and a warning about what a token can do with the Kubernetes
API, refer to the
[User Guide's API Tokens](../../50-user-guide/50-security/25-api-tokens.md#permissions)
documentation.

## Creating Tokens

To generate a new token associated with a system-level role:

```shell
kargo create token --system --role kargo-admin kargo-admin-token-1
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

List all tokens associated with a specific system-level role:

```shell
kargo get tokens --system
```

```shell
NAME                  ROLE          KARGO MANAGED   AGE
kargo-admin-token-1   kargo-admin   true            5m
```

List tokens associated with a specific system-level role:

```shell
kargo get tokens --system --role kargo-admin
```

Retrieve details about a specific token (note that the token value will be
redacted):

```shell
kargo get token --system kargo-admin-token-1 -o yaml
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
`kubernetes:system:serviceaccount:<kargo-namespace>:<role>`, and the API server's
request log names the same actor on every request the token makes.

To find out who minted a token, look at its `kargo.akuity.io/create-actor`
annotation:

```shell
kargo get token --system kargo-admin-token-1 -o yaml
```

## Deleting Tokens

To delete a token when it's no longer needed or to rotate credentials:

```shell
kargo delete token --system kargo-admin-token-1
```

```shell
token.kargo.akuity.io/kargo-admin-token-1 deleted
```

Verify the token has been deleted:

```shell
kargo get tokens --system
```
