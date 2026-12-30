// Links as text, in one look. Literal strings, so Tailwind finds them here.

/** A link inside a sentence, told from the words around it by its line. */
export const TEXT_LINK =
  "text-foreground underline decoration-muted-foreground/60 underline-offset-2 hover:decoration-current";

/**
 * A link that stands on its own in a row or a header: at least 24px tall for
 * a pointer and 44px for a finger.
 */
export const LINK_TARGET =
  "inline-flex min-h-6 items-center pointer-coarse:min-h-11";
