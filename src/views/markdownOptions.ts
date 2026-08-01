// Shared between TaskPage (edit) and NewTaskPage (create) so their notes
// fields render markdown identically. Notes are shared across the household
// (anyone can view/edit any task per §4.4's trust model), so raw
// HTML-in-markdown is disabled — treat it as literal text rather than
// parsing it, since one member's notes render directly in every other
// member's browser.
export const MARKDOWN_OPTIONS = {
  disableParsingRawHTML: true,
  overrides: {
    p: { props: { className: 'mb-2 last:mb-0' } },
    strong: { props: { className: 'font-extrabold' } },
    a: { props: { className: 'underline', target: '_blank', rel: 'noopener noreferrer' } },
    ul: { props: { className: 'mb-2 list-disc pl-5 last:mb-0' } },
    ol: { props: { className: 'mb-2 list-decimal pl-5 last:mb-0' } },
    li: { props: { className: 'mb-0.5' } },
    code: { props: { className: 'bg-canvas px-1 font-mono text-[13px]' } },
    pre: { props: { className: 'mb-2 overflow-x-auto bg-canvas p-2 font-mono text-[13px]' } },
    h1: { props: { className: 'mb-1 text-lg font-extrabold uppercase' } },
    h2: { props: { className: 'mb-1 text-base font-extrabold uppercase' } },
    h3: { props: { className: 'mb-1 text-sm font-extrabold uppercase' } },
  },
} as const;
