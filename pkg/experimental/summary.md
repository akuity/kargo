# Experiment: a generated client with Kargo's own types

The Go client in `pkg/x/client/generated` is generated from `swagger.json` by
openapi-generator, with its own copy of every model. The experiment generates
a second client, in `pkg/experimental/client/generated`, that uses Kargo's own
Go types instead -- `api/v1alpha1` and the server's response types -- through
openapi-generator's configuration alone, without post-editing the output.

## Files

| Path | What it is |
|------|------------|
| `hack/codegen/generate-experimental-go-client.sh` | Copy of `generate-go-client.sh` generating the experimental client |
| `hack/codegen/experimental-go-client-config.yaml` | openapi-generator configuration holding the type overrides |
| `pkg/experimental/tools/` | Helper scripts used along the way (see below) |
| `pkg/experimental/client/generated/` | The generated client |
| `pkg/experimental/client/client.go` | Hand-written wrapper making raw requests (see below) |

Regenerate and check, from the repository root:

```sh
hack/codegen/generate-experimental-go-client.sh
go build ./pkg/experimental/client/...
go run ./pkg/experimental/tools/unused-models pkg/experimental/client/generated
```

Set `JQ=/usr/bin/jq` (or wherever jq is) if `hack/bin/jq` was installed for
another platform, as happens when it is installed from the dev container.

The script differs from the original in only a few ways:

- it writes to `pkg/experimental/client/generated`;
- it reads the type mappings from the configuration file;
- the client belongs to the root module, where the types it uses live, so
  the last step builds it there rather than tidying a module of its own.

`swagger.json` and the vendored templates are shared with the original.

## Overriding a type

`typeMappings` alone doesn't work. The go generator turns every reference to
a schema into a model name and camelizes it, so a mapping to
`v1alpha1.Freight` comes out as `KargoapiFreight`, and references never reach
`typeMappings`. Four mappings per type work around it:

```yaml
modelNameMappings:
  Freight: KargoapiFreight            # placeholder: references now miss the
                                      # schema and fall through to typeMappings
typeMappings:
  KargoapiFreight: v1alpha1.Freight   # the Go type used in their place
importMappings:
  KargoapiFreight: github.com/akuity/kargo/api/v1alpha1
schemaMappings:
  Freight: v1alpha1.Freight           # skips generating the model; value unused
```

- The placeholder name never appears in the output. It must not be the
  schema's own name, and it must already be camel case, without dots.
- The templates quote an import path as given, so there is no import alias.
  The type is qualified with the package's own name, such as `v1alpha1`,
  `targetstatusstore` or `targetstatuses`.
- **A request body can't be overridden.** A body parameter's type is named
  without consulting `typeMappings`, so the placeholder leaks into the code
  and the build fails. `Target` was the one case: `POST` and `PUT` of a
  Target took it directly as the body. The server was changed so that they no
  longer do.

## What is overridden

31 types are fully overridden:

- Base and list types from `api/v1alpha1` (21): `Freight`, `Promotion`,
  `Stage`, `Warehouse`, `PromotionTask`, `ClusterPromotionTask`,
  `PromotionRequest`, `PromotionRollout` and `Target`, each with its list
  type, plus `Project`, `ProjectConfig` and `ClusterConfig`. `ProjectList`,
  `ProjectConfigList` and `ClusterConfigList` aren't in `swagger.json`.
- Two `api/v1alpha1` subtypes that the server's own request and response
  types still use: `FreightOrigin` and `TargetUpdateStrategy`.
- `TargetState`, as `targetstatusstore.State`.
- Seven Target status models, as the `pkg/server/targetstatuses` types the
  server sends:

  | Model | Type |
  |-------|------|
  | `TargetStatusEntry` | `Entry` |
  | `TargetFreight` | `Freight` |
  | `TargetStatusList` | `EntryList` |
  | `TargetStatusSummary` | `Summary` |
  | `TargetStatusStageSummary` | `StageSummary` |
  | `TargetPromotion` | `Promotion` |
  | `TargetPromotionList` | `PromotionList` |

  The `pkg/database/targetstatusstore` types of similar names have no JSON
  tags and a different shape, so they can't decode these responses.

Before overriding, the 126 type names shared by `api/v1alpha1` and the
generated models were compared by JSON field names. All of them matched;
field types were not compared.

## Skipping unused models

Overriding the base and list types left the subtypes they hold unused, as
expected. Another 104 models were added to `schemaMappings` alone, which only
stops a model being generated:

- 103 of them are `api/v1alpha1` subtypes, such as `StageSpec`,
  `PromotionStep`, `WarehouseSpec`, `DiscoveryResult` and the webhook
  receiver configs.
- The other is `V1Condition`, Kubernetes' `metav1.Condition`.

References to a skipped model are left as they are. So a skipped schema that
something uses again fails the build with an "undefined" error, and it has to
be overridden or dropped from the list.

The openapi-generator has no option to skip unused models. The only built-in
skip is `skipFormModel`. `unused-models` finds them instead:

1. It starts from the client's non-model files: operations and the client.
2. It follows type references through the models.
3. It prints, sorted, the models never reached, ready for `schemaMappings`.

Names of fields, methods, functions and composite-literal keys don't count as
references. Otherwise the field `VersionInfo.GitCommit` would keep the
`GitCommit` model. Both clients report no unused models now.

## Result

- The experimental client has 237 model files against the stock client's 372.
- Operations take and return Kargo's types: `GetFreight` returns
  `*v1alpha1.Freight`, and `ListTargetStatuses` returns
  `*targetstatuses.EntryList`.
- Generated models that refer to the overridden types use Kargo's types too:
  `CreateFreightRequest.Freight` is a `*v1alpha1.Freight`. Models with no
  Kargo counterpart are still generated, such as server request types and
  Kubernetes or Argo Rollouts types.

It builds and vets with no lint issues. Responses haven't been checked
against a running server.

### Parsing differs from the stock client

The generated client reads the whole body and, below status 300, decodes it
with `json.Unmarshal`. Most generated models define an `UnmarshalJSON` that:

- checks that required properties are present;
- decodes with `DisallowUnknownFields`, so a field added by a newer server
  fails an older client.

The overridden types are decoded the way the server encodes them. There is no
required-property check, unknown fields are ignored, and the types' own
unmarshalling, such as `WarehouseSpec`'s subscriptions, applies.

### Costs

- **Dependencies:** the stock client is a module of its own with 201
  dependency packages. The experimental client lives in the root module and
  pulls in 1,058, including:
  - Kubernetes API machinery, through `api/v1alpha1`;
  - gin and pgx, through `pkg/server/targetstatuses`.

  A real client shouldn't import a server package. The Target status types
  would have to move to a package without server dependencies first.
- **Maintenance:** each overridden type costs four entries in the
  configuration, which holds 31 overrides and 135 schema mappings in all. The
  skip list goes stale as the spec changes, and needs `unused-models` and a
  build to keep it right.
- **Placeholders:** the placeholder names, `Kargoapi<Type>`, are only the
  configuration's internal keys. Some of the types they stand for aren't in
  `kargoapi`.

## Helper scripts

The scripts in `pkg/experimental/tools/` were used to decide what to override
and skip. Run them from the repository root:

- **`list-resource-types.sh`** lists the base and list types of
  `api/v1alpha1`: the structs holding `metav1.ObjectMeta` or `metav1.ListMeta`.
  For each one, it shows whether it is a CRD and whether `swagger.json`
  defines it.

  ```sh
  pkg/experimental/tools/list-resource-types.sh
  ```

  It needs jq; set `JQ` to choose one.

- **`compare-types`** compares the types a package and a generated client
  both declare, by JSON field names only. It prints `SAME`, `DIFF` with the
  fields only one side has, or `NONSTRUCT` for non-struct types.

  ```sh
  go run ./pkg/experimental/tools/compare-types api/v1alpha1 pkg/x/client/generated
  ```

  Against the stock client, it finds 122 types the same and three string
  enums. The one `DIFF`, `PromotionPolicySelector`, is the same on the wire:
  the API type embeds `*metav1.LabelSelector` inline, and the client spells
  out its fields.

- **`unused-models`** lists the generated models the client doesn't use, as
  described above.

  ```sh
  go run ./pkg/experimental/tools/unused-models pkg/experimental/client/generated
  ```

## The hand-written wrapper

`pkg/experimental/client/client.go` predates the generated client and wraps
the stock one, `pkg/x/client/generated`. It makes requests with the generated
client's configuration but without its parsing:

- `doRaw` builds a request from a method, path, query map and raw body.
- `GetFreightRaw` and `CreateFreightRaw` return the body as it is.
- `GetFreight` and `CreateFreight` decode it into `v1alpha1.Freight`.
  `CreateFreight` also reports whether the Freight was created (201) or
  already existed (200).

The experimental generated client makes such hand-written decoding
unnecessary for the overridden types. The wrapper hasn't been moved onto it.
