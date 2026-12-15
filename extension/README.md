# Run context extensions

The `resource/` package defines the inputs and outputs for ChangeSet enrichment
and binding candidate lookup. Its `httpclient/` adapter calls the endpoints
configured on a Scene. See [Run context plugins](../docs/extensions.md#optional-run-context-plugins)
for configuration and [resource bindings](../docs/extensions.md#resource-bindings)
for how the server selects a Policy.

The [provider design](../docs/extensions.md#planned-providers) describes future
server extensions. Only the Run context contracts are implemented here.
