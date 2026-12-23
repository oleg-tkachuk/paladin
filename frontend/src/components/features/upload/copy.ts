/**
 * What "Replace existing" does (ADR-0054): in a bucket with versioning off an
 * upload to a taken key is refused unless the caller asks to replace it, and
 * the replaced bytes are deleted; with versioning on the old object is kept
 * as a version whatever the box says.
 */
export const REPLACE_EXISTING_HELP =
  "Overwrite an object already at the same key. With versioning off its bytes are deleted; with versioning on it is kept as an older version anyway.";
