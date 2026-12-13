# GuardrailSpec document rules

This package implements strict YAML validation, the embedded
[`guardrailspec.schema.json`](guardrailspec.schema.json) document contract,
semantic checks, canonical JSON encoding, SHA-256 digest and document size limit.
Validation tests live beside the implementation.

Validation first checks the original YAML nodes for UTF-8, byte/depth/node limits,
duplicate mapping keys, anchors/aliases, custom tags and scalar spellings. JSON
Schema then checks field types, required and unknown fields, identifiers, lengths,
array sizes and verdict values. Go retains Unicode-blank text checks, Check and
evidence ID uniqueness, default validity and canonicalization. Schema failures are
reported alongside semantic checks in the existing order and error format.
The schema is compiled once from embedded resources without external loading;
Draft identity extraction still accepts incomplete documents.

Drafts can remain incomplete. Publication validates the exact reviewed Draft or a
complete directly published document. Draft editing uses last-write-wins; it
does not have a Draft version counter. The publication transaction compares the
reviewed YAML with the stored Draft before creating a Revision.

The application prepares validated publication commands. Storage owns locking,
idempotency, immutable Revision creation, activation compare-and-swap and required
audit writes. This domain package has no Scene, HTTP, authentication, SQL or
platform-provider dependency. See
[Scenes and Specs](../../../docs/scenes-and-specs.md) for the public workflow.
