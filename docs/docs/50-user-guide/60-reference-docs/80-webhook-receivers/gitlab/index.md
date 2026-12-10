---
sidebar_label: GitLab
---

# GitLab Webhook Receiver

The GitLab webhook receiver responds to `push`, `tag_push`, and
`merge_request` events originating from GitLab repositories.

The receiver responds to `push` and `tag_push` events by _refreshing_
`Warehouse` resources subscribed to those repositories. When a Warehouse has
`includePaths` or `excludePaths` configured, the receiver extracts the list of
changed files from the push event and only refreshes the Warehouse if the
changed files match those path filters.

The receiver responds to `merge_request` events with a `close` or `merge`
action by _refreshing_ all running `Promotion` resources that are waiting on
the closed merge request via a
[`git-wait-for-pr`](../../30-promotion-steps/git-wait-for-pr.md) step. This
enables near-instant detection of MR merges and closures instead of relying on
the default polling interval. Events with other actions (e.g. `open`,
`update`) are acknowledged with an HTTP `200` status code but produce no side
effects.

:::note

GitLab limits the `commits` array in push webhook payloads to **20 commits**.
If a push contains more than 20 commits, Kargo detects the truncation and
skips path filtering for that event, refreshing all matching Warehouses
unconditionally.

:::

:::info

"Refreshing" a `Warehouse` resource means enqueuing it for immediate
reconciliation by the Kargo controller, which will execute the discovery of
new artifacts from all repositories to which that `Warehouse` subscribes.

:::

:::info

"Refreshing" a `Promotion` resource means enqueuing it for immediate
reconciliation. The
[`git-wait-for-pr`](../../30-promotion-steps/git-wait-for-pr.md) step will
then call the Git provider's API to detect whether the MR has been merged or
closed, and proceed accordingly.

:::

:::info

The GitLab webhook receiver also works with GitLab Dedicated and GitLab
Self Managed, although some URLs in this document may need to be adjusted
accordingly.

:::

## Configuring the Receiver

A GitLab webhook receiver must reference a Kubernetes `Secret` resource with a
`secret-token` key in its data map, and optionally a `signing-token` key:

- `secret-token` holds a complex value of your choosing. Kargo always uses it to
  build a hard-to-guess URL for the receiver.

- `signing-token` holds the signing token GitLab generates for the webhook.
  When this key is present, GitLab signs every request with it and the receiver
  verifies each signature. It also rejects requests with a `webhook-timestamp`
  more than five minutes from the current time, which protects against replayed
  requests. Signing tokens require GitLab 19.1 or later, and are the method
  GitLab recommends.

When the `Secret` contains a `signing-token` key, the receiver checks only the
signature, so there is no need to register `secret-token` with GitLab. Without
a `signing-token` key, `secret-token` must be registered with GitLab as the
webhook's secret token. GitLab then sends it as-is in the `X-Gitlab-Token`
header of every request, protected only by TLS, and the receiver compares it
with the value in the `Secret`.

The signing token never affects the receiver's URL, so you can add or rotate one
without updating the URL registered with GitLab.

:::note

The following commands are suggested for generating and base64-encoding a
complex secret token:

```shell
secret_token=$(openssl rand -base64 48 | tr -d '=+/' | head -c 32)
echo "Secret token: $secret_token"
echo "Encoded secret token: $(echo -n $secret_token | base64)"
```

:::

```yaml
apiVersion: kargo.akuity.io/v1alpha1
kind: Project
metadata:
  name: kargo-demo
---
apiVersion: v1
kind: Secret
metadata:
  name: gl-wh-secret
  namespace: kargo-demo
  labels:
    kargo.akuity.io/cred-type: generic
data:
  secret-token: <base64-encoded secret token>
  # Optional; see "Registering with GitLab"
  signing-token: <base64-encoded signing token>
---
apiVersion: kargo.akuity.io/v1alpha1
kind: ProjectConfig
metadata:
  name: kargo-demo
  namespace: kargo-demo
spec:
  webhookReceivers:
  - name: gl-wh-receiver
    gitlab:
      secretRef:
        name: gl-wh-secret
```

## Retrieving the Receiver's URL

Kargo will generate a hard-to-guess URL from the receiver's configuration. This
URL can be obtained using a command such as the following:

```shell
kubectl get projectconfigs kargo-demo \
  -n kargo-demo \
  -o=jsonpath='{.status.webhookReceivers}'
```

## Registering with GitLab

1. Navigate to the webhooks dashboard.

    Where you can find these settings varies based on the scope at which you'd
    like to enable your webhooks. Webhooks can be enabled for a single project
    (repository) or for all projects (repositories) in a group.

    <Tabs groupId="navigation">
    <TabItem value="project-scope" label="Project Scope" default>

    Navigate to `https://gitlab.com/<namespace>/<project>/-/hooks`, where
    `<namespace>` has been replaced with a GitLab username and
    `<project>` has been replaced with the name of a project belonging to that
    namespace and for which you are an administrator.

    </TabItem>
    <TabItem value="group-scope" label="Group Scope" default>

    Navigate to `https://gitlab.com/groups/<group>/-/hooks`, where
    `<group>` has been replaced with a GitLab group name for which you are an
    owner of the group.

    </TabItem>
    </Tabs>

    :::caution

    If you configure identical webhooks affecting a given project at _both_
    the project level and group level, both webhooks will be triggered by
    applicable events in that project.
    :::

1. Click <Hlt>Add new webhook</Hlt>.

    ![Settings](./img/settings.png "Settings")

1. Complete the <Hlt>Webhooks</Hlt> form:

    ![Webhooks Form](./img/add-webhook-form.png "Webhooks Form")

    1. Enter a descriptive name in the <Hlt>Name</Hlt> field.

    1. Complete the <Hlt>URL</Hlt> field using the URL
       [for the webhook receiver](#retrieving-the-receivers-url).

    1. Configure authentication using one of the following:

        - To use a signing token (recommended, GitLab 19.1 or later), select
          <Hlt>Generate signing token</Hlt>. GitLab displays the token only
          once. Assign it, base64-encoded, to the `signing-token` key of the
          `Secret` resource referenced by the
          [webhook receiver's configuration](#configuring-the-receiver).

        - Otherwise, complete the <Hlt>Secret token</Hlt> field using the
          (unencoded) value assigned to the `secret-token` key of that
          `Secret`.

    1. In the <Hlt>Trigger</Hlt> section, ensure <Hlt>Push events</Hlt> is
       selected.

        If you use PR-based promotion workflows (i.e. promotions that include a
        [`git-wait-for-pr`](../../30-promotion-steps/git-wait-for-pr.md) step),
        also select <Hlt>Merge request events</Hlt>. This enables Kargo to
        detect MR merges and closures near-instantly instead of relying on the
        default polling interval.

    1. Click <Hlt>Add webhook</Hlt>.

1. From the <Hlt>Webhooks settings</Hlt> page, verify connectivity by expanding
   the <Hlt>Test</Hlt> dropdown menu next to your webhook and selecting
   <Hlt>Push events</Hlt>.

    ![Webhooks](./img/webhooks.png "Webhooks")

    ![Test Button](./img/test-button.png "Test Button")

    :::note

    This is safe to do because the test payload will lack the necessary
    details to successfully refresh `Warehouse` resources subscribed to the
    repository.
    :::

    If the test `push` event was delivered successfully, a success message will
    appear at the top of the <Hlt>Webhooks settings</Hlt> page.

    :::info

    If the test event is not successful, troubleshoot by clicking the
    <Hlt>Edit</Hlt> button next to your webhook, then scrolling down to the
    <Hlt>Recent events</Hlt> section to view details of the failed request.
    :::

:::info

For additional information on configuring GitLab webhooks, refer directly to the
[GitLab Docs](https://docs.gitlab.com/user/project/integrations/webhooks/).

:::
