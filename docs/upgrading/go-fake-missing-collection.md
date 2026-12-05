## release/v0.7.0, sdk/python/v0.156.0, sdk/go/v0.156.0 — the Go test fake lists only collections that exist

`paladintest.Server` listed any collection, the same empty page for one that
existed and one that did not. As the server now does, listing a collection
that does not exist is `not_found`. In the fake a collection exists once the
test names it with `Collection` or `PublicCollection`, bootstraps it with
`EnsureTenantStorage`, or puts an object in it; a `paladin.CollectionName`
built by hand and never used is not found. A malformed `parent` is
`invalid_argument`.
