## release/v0.7.0 — reads over a missing collection answer not_found

`ListObjects` (its folders and facet counts included), `CountObjects` and
`ListDistinctTags` answered an empty success for a collection that does not
exist, the same answer an empty collection gets. They now answer
`not_found`, once the caller's authorization has passed; a caller the
policy denies is still denied, and learns nothing of which collections
exist. A client that listed a collection it had not created yet and read
the empty page as "nothing there" now has to handle `not_found`.
