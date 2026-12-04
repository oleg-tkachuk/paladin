## sdk/python/v0.156.0, sdk/go/v0.156.0 — the Python test fake lists only collections that exist

`paladin.testing.FakePaladin` listed any collection, the same empty page for
one that existed and one that did not. As the server now does, listing a
collection that does not exist raises `NotFoundError`. In the fake a
collection exists once the test names it with `fake.collection()` or
`fake.public_collection()`, bootstraps it with `EnsureTenantStorage`, or puts
an object in it; a `CollectionName` built by hand and never used is not
found. A malformed `parent` is refused as `InvalidArgumentError`.
