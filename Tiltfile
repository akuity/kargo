trigger_mode(TRIGGER_MODE_MANUAL)
allow_k8s_contexts('orbstack')

load('ext://namespace', 'namespace_create')

# Install cluster-level prerequisites. These use local_resource (not k8s_yaml)
# so that tilt down will NOT remove them.
local_resource(
  'ensure-cert-manager',
  'helm status cert-manager -n cert-manager > /dev/null 2>&1 || make hack-install-cert-manager',
  labels = ['prereqs'],
)
local_resource(
  'ensure-argocd',
  'helm status argocd -n argocd > /dev/null 2>&1 || make hack-install-argocd',
  labels = ['prereqs'],
)
local_resource(
  'ensure-argo-rollouts',
  'helm status argo-rollouts -n argo-rollouts > /dev/null 2>&1 || make hack-install-argo-rollouts',
  labels = ['prereqs'],
)

# Regenerate pgx code from SQL before the back end compiles. sqlc only writes
# to pkg/database, which back-end-compile watches, so the two chain naturally.
# It is parallel-safe because it does not touch anything an image build reads.
local_resource(
  'codegen-db',
  cmd = 'make codegen-db',
  deps = ['db/migrations', 'db/queries', 'sqlc.yaml'],
  labels = ['native-processes'],
  trigger_mode = TRIGGER_MODE_AUTO,
  allow_parallel = True,
)
local_resource(
  'back-end-compile',
  'CGO_ENABLED=0 GOOS=linux GOARCH=$(go env GOARCH) go build -o bin/controlplane/kargo ./cmd/controlplane',
  deps=[
    'api/',
    'cmd/controlplane/',
    'db/',
    'internal/',
    'pkg/',
    'go.mod',
    'go.sum'
  ],
  resource_deps = ['codegen-db'],
  labels = ['native-processes'],
  trigger_mode = TRIGGER_MODE_AUTO
)
local_resource(
  'credential-helper-compile',
  'CGO_ENABLED=0 GOOS=linux GOARCH=$(go env GOARCH) go build -o bin/credential-helper ./cmd/credential-helper',
  deps=['cmd/credential-helper/'],
  labels = ['native-processes'],
  trigger_mode = TRIGGER_MODE_AUTO
)
local_resource(
  'helm-wrapper-compile',
  'CGO_ENABLED=0 GOOS=linux GOARCH=$(go env GOARCH) go build -o bin/helm-wrapper ./cmd/helm-wrapper',
  deps=['cmd/helm-wrapper/'],
  labels = ['native-processes'],
  trigger_mode = TRIGGER_MODE_AUTO
)
# kargo-yaml is Rust, and the image needs a static Linux binary of it. Building
# the Dockerfile's kargo-yaml stage makes one for the cluster's architecture on
# any host with nothing but Docker, using the same toolchain and recipe as the
# published image, and BuildKit's cache mounts keep rebuilds incremental.
local_resource(
  'kargo-yaml-compile',
  'docker buildx build --platform linux/$(go env GOARCH) --target kargo-yaml --output type=local,dest=bin .',
  deps=['cmd/kargo-yaml/'],
  # Where a local cargo build puts its output. Watching it would rebuild the
  # binary after every cargo command.
  ignore=['cmd/kargo-yaml/target'],
  labels = ['native-processes'],
  trigger_mode = TRIGGER_MODE_AUTO
)

# Every workload that runs the Kargo image must wait for all of the binaries
# that are compiled natively and copied into that image. Otherwise, whichever
# workload builds the image first can do so before a binary exists.
kargo_image_deps = [
  'back-end-compile',
  'credential-helper-compile',
  'helm-wrapper-compile',
  'kargo-yaml-compile'
]

docker_build(
  'ghcr.io/akuity/kargo',
  '.',
  only = [
    'bin/controlplane/kargo',
    'bin/credential-helper',
    'bin/helm-wrapper',
    'bin/kargo-yaml'
  ],
  target = 'back-end-dev', # Just the back end, built natively, copied to the image
)

docker_build(
  'kargo-ui',
  '.',
  only = ['ui/'],
  target = 'ui-dev', # Just the font end, served by vite, live updated
  live_update = [sync('ui', '/ui')]
)

namespace_create('kargo')
k8s_resource(
  new_name = 'namespaces',
  objects = [
    'kargo:namespace',
    'kargo-shared-resources:namespace',
    'kargo-system-resources:namespace'
  ],
  labels = ['kargo']
)

# The chart's dependencies (e.g. NATS) must be present before it can be
# rendered. Only fetch them when any are missing or out of date.
# `helm dependency build` requires each dependency's repository to be known to
# Helm, so they are added to a repository config belonging to this project
# instead of the developer's own.
local(
  "helm dependency list charts/kargo | awk 'NR > 1 && NF && $NF != \"ok\" { exit 1 }' || " +
  "{ helm repo add nats https://nats-io.github.io/k8s/helm/charts/ && helm dependency build charts/kargo; }",
  env = {
    'HELM_REPOSITORY_CONFIG': '.helm/repositories.yaml',
    'HELM_REPOSITORY_CACHE': '.helm/cache'
  },
  quiet = True,
)

kargo_base_path = os.environ.get('KARGO_BASE_PATH', '')
chart = helm(
  './charts/kargo',
  name = 'kargo',
  namespace = 'kargo',
  values = 'hack/tilt/values.dev.yaml',
  set = [
    'externalWebhooksServer.host=' + os.environ.get('KARGO_EXTERNAL_WEBHOOKS_SERVER_HOSTNAME', 'localhost:30083'),
    'externalWebhooksServer.tls.terminatedUpstream=' + os.environ.get('KARGO_EXTERNAL_WEBHOOKS_SERVER_TLS_TERMINATED_UPSTREAM', 'false'),
    'api.basePath=' + kargo_base_path
  ]
)
k8s_yaml(chart)
# Normally the API server serves up the front end, but we want live updates
# of the UI, so we're breaking it out into its own separate deployment here.
# The __KARGO_BASE_PATH__ placeholder in the manifest is substituted so the UI
# pod runs Vite with the same basePath the API server is configured with.
k8s_yaml(blob(
  str(read_file('hack/tilt/ui.yaml')).replace('__KARGO_BASE_PATH__', kargo_base_path)
))
k8s_yaml('hack/tilt/gpg-secret.yaml')

# The chart's bundled PostgreSQL, enabled by hack/tilt/values.dev.yaml.
k8s_resource(
  workload = 'kargo-postgres',
  new_name = 'postgres',
  port_forwards = ['15432:5432'],
  objects = ['kargo-postgres:secret', 'kargo-postgres:serviceaccount'],
  resource_deps = ['namespaces'],
  labels = ['kargo'],
  trigger_mode = TRIGGER_MODE_AUTO,
)

# The chart's migration Job runs the `migrate` subcommand from the same image
# as every other workload, so it goes through the same host compile and image
# build. Like them it deploys once at startup and then only on a manual
# trigger, which keeps a migration still being written from being applied
# early. Its name carries a hash of its pod template, so it is read from the
# rendered chart rather than hard-coded.
migrate_job = [
  o['metadata']['name']
  for o in decode_yaml_stream(chart)
  if o['kind'] == 'Job' and o['metadata']['name'].startswith('kargo-migrate-')
][0]
k8s_resource(
  workload = migrate_job,
  new_name = 'db-migrate',
  objects = [
    'kargo-migrate:configmap',
    'kargo-migrate:serviceaccount',
  ],
  resource_deps = kargo_image_deps + ['postgres'],
  labels = ['kargo'],
)

k8s_resource(
  new_name = 'common',
  labels = ['kargo'],
  objects = [
    'kargo-admin:clusterrole',
    'kargo-admin:clusterrolebinding',
    'kargo-admin:role',
    'kargo-admin:rolebinding',
    'kargo-admin:serviceaccount',
    'kargo-project-admin:clusterrole',
    'kargo-project-creator:clusterrole',
    'kargo-project-creator:clusterrolebinding',
    'kargo-project-creator:serviceaccount',
    'kargo-project-secrets-reader:clusterrole',
    'kargo-ca:certificate',
    'kargo-ca:issuer',
    'kargo-selfsigned:issuer',
    'kargo-shared-resources-admin:role',
    'kargo-shared-resources-admin:rolebinding',
    'kargo-shared-resources-reader:role',
    'kargo-shared-resources-reader:rolebinding',
    'kargo-system-resources-reader:role',
    'kargo-system-resources-admin:role',
    'kargo-system-resources-reader:rolebinding',
    'kargo-system-resources-admin:rolebinding',
    'kargo-user:clusterrole',
    'kargo-user:clusterrolebinding',
    'kargo-user:serviceaccount',
    'kargo-viewer:clusterrole',
    'kargo-viewer:serviceaccount',
    'kargo-viewer:clusterrolebinding'
  ],
  resource_deps = ['ensure-cert-manager']
)

k8s_resource(
  workload = 'kargo-nats',
  new_name = 'nats',
  labels = ['kargo'],
  objects = [
    'kargo-nats-config:configmap',
    'kargo-nats:poddisruptionbudget'
  ],
  resource_deps = ['namespaces']
)

k8s_resource(
  workload = 'kargo-api',
  new_name = 'api',
  port_forwards = [
    '30081:8080'
  ],
  labels = ['kargo'],
  objects = [
    'kargo-api:clusterrole',
    'kargo-api:clusterrolebinding',
    'kargo-api:configmap',
    'kargo-api:role',
    'kargo-api:rolebinding',
    'kargo-api:secret',
    'kargo-api:serviceaccount',
    'kargo-api-internal:certificate',
    'kargo-api-rollouts:clusterrole',
    'kargo-api-rollouts:clusterrolebinding'
  ],
  resource_deps = kargo_image_deps + ['dex-server', 'db-migrate', 'nats']
)

k8s_resource(
  workload = 'kargo-controller',
  new_name = 'controller',
  labels = ['kargo'],
  objects = [
    'kargo-controller:clusterrole',
    'kargo-controller:clusterrolebinding',
    'kargo-controller:configmap',
    'kargo-controller:role',
    'kargo-controller:rolebinding',
    'kargo-controller:serviceaccount',
    'kargo-controller-argocd:clusterrole',
    'kargo-controller-argocd:clusterrolebinding',
    'kargo-controller-read-secrets:clusterrole',
    'kargo-controller-rollouts:clusterrole',
    'kargo-controller-rollouts:clusterrolebinding',
    'kargo-controller-shared-resources-reader:rolebinding',
    'kargo-controller-system-resources-reader:rolebinding',
    'kargo-shared-resources-controller-reader:role',
    'kargo-controller-token-requester:role',
    'kargo-controller-token-requester:rolebinding',
    'kargo-test-gpg-signing-key:secret'
  ],
  resource_deps = kargo_image_deps + ['nats']
)

k8s_resource(
  workload = 'kargo-dex-server',
  new_name = 'dex-server',
  labels = ['kargo'],
  objects = [
    'kargo-dex-server:certificate',
    'kargo-dex-server:secret',
    'kargo-dex-server:serviceaccount'
  ],
  resource_deps = ['ensure-cert-manager']
)

k8s_resource(
  workload = 'kargo-external-webhooks-server',
  new_name = 'external-webhooks-server',
  port_forwards = [
    '30083:8080'
  ],
  labels = ['kargo'],
  objects = [
    'kargo-external-webhooks-server:clusterrole',
    'kargo-external-webhooks-server:clusterrolebinding',
    'kargo-external-webhooks-server:configmap',
    'kargo-external-webhooks-server:serviceaccount'
  ],
  resource_deps = kargo_image_deps
)

k8s_resource(
  workload = 'kargo-garbage-collector',
  new_name = 'garbage-collector',
  labels = ['kargo'],
  objects = [
    'kargo-garbage-collector:clusterrole',
    'kargo-garbage-collector:clusterrolebinding',
    'kargo-garbage-collector:configmap',
    'kargo-garbage-collector:serviceaccount'
  ],
  resource_deps = kargo_image_deps
)

k8s_resource(
  workload = 'kargo-management-controller',
  new_name = 'management-controller',
  labels = ['kargo'],
  objects = [
    'kargo-management-controller:clusterrole',
    'kargo-management-controller:clusterrolebinding',
    'kargo-management-controller:configmap',
    'kargo-management-controller:serviceaccount'
  ],
  resource_deps = kargo_image_deps + ['db-migrate', 'nats']
)

k8s_resource(
  workload = 'kargo-ui',
  new_name = 'ui',
  port_forwards = [
    '30082:3333'
  ],
  labels = ['kargo'],
  trigger_mode = TRIGGER_MODE_AUTO
)

k8s_resource(
  workload = 'kargo-webhooks-server',
  new_name = 'kubernetes-webhooks-server',
  labels = ['kargo'],
  objects = [
    'kargo:mutatingwebhookconfiguration',
    'kargo:validatingwebhookconfiguration',
    'kargo-webhooks-server:certificate',
    'kargo-webhooks-server:clusterrole',
    'kargo-webhooks-server:clusterrolebinding',
    'kargo-webhooks-server:configmap',
    'kargo-webhooks-server-generic-gc:clusterrole',
    'kargo-webhooks-server-generic-gc:clusterrolebinding',
    'kargo-webhooks-server:serviceaccount',
    'kargo-webhooks-server-ns-controller:clusterrole',
    'kargo-webhooks-server-ns-controller:clusterrolebinding'
  ],
  resource_deps = kargo_image_deps + ['ensure-cert-manager', 'nats']
)

k8s_resource(
  new_name = 'crds',
  objects = [
    'clusterconfigs.kargo.akuity.io:customresourcedefinition',
    'clusterpromotiontasks.kargo.akuity.io:customresourcedefinition',
    'freights.kargo.akuity.io:customresourcedefinition',
    'projectconfigs.kargo.akuity.io:customresourcedefinition',
    'projects.kargo.akuity.io:customresourcedefinition',
    'promotions.kargo.akuity.io:customresourcedefinition',
    'promotiontasks.kargo.akuity.io:customresourcedefinition',
    'stages.kargo.akuity.io:customresourcedefinition',
    'warehouses.kargo.akuity.io:customresourcedefinition'
  ],
  labels = ['kargo']
)
