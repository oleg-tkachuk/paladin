## release/v0.7.0, sdk/python/v0.156.0, sdk/go/v0.156.0 — an object names its current version

`Object` has a new output-only field, `current_version`: the resource name of
the version the object reads as (`{object name}/versions/{version_id}`, as
`ListObjectVersions` names it). `GetObject`, `LookupObject` and `ListObjects`
fill it; it is empty for an object with no versions recorded. Before, only
`ListObjectVersions`' `is_current` said which version was current. The
console shows it as "Current version" on the object's Specs.
