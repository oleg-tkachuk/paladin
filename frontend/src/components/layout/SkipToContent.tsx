"use client";

/** The page's content, where the skip link lands. */
export const MAIN_ID = "main-content";
export const SKIP_LABEL = "Skip to content";

/** The first stop of the Tab key: past the navigation, to the page. */
export function SkipToContent() {
  return (
    <a
      href={`#${MAIN_ID}`}
      // Focus moves without the hash: a list keeps its state in the URL.
      onClick={(e) => {
        e.preventDefault();
        document.getElementById(MAIN_ID)?.focus();
      }}
      className="sr-only focus:not-sr-only focus:fixed focus:top-2 focus:left-2 focus:z-50 focus:rounded-md focus:bg-popover focus:px-3 focus:py-2 focus:text-sm focus:font-medium focus:shadow-floating focus:ring-2 focus:ring-ring"
    >
      {SKIP_LABEL}
    </a>
  );
}
