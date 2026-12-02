export type TextPart = { text: string; match: boolean };

// splitOnMatch cuts text into the runs that match query and the runs between
// them, case-insensitively, so every occurrence can be marked the way a
// browser's find-in-page marks it. An empty query matches nothing.
export const splitOnMatch = (text: string, query: string): TextPart[] => {
  const needle = query.toLowerCase();
  if (!needle) {
    return text ? [{ text, match: false }] : [];
  }

  const haystack = text.toLowerCase();
  const parts: TextPart[] = [];
  let from = 0;
  let at = haystack.indexOf(needle);
  while (at !== -1) {
    if (at > from) {
      parts.push({ text: text.slice(from, at), match: false });
    }
    parts.push({ text: text.slice(at, at + needle.length), match: true });
    from = at + needle.length;
    at = haystack.indexOf(needle, from);
  }
  if (from < text.length) {
    parts.push({ text: text.slice(from), match: false });
  }
  return parts;
};
