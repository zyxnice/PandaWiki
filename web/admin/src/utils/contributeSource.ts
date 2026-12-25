// The source code of a contribution as the reviewer reads it: line by line
// next to the original, with nothing left out. Kept free of UI imports so it
// can be tested alone.

/** no: number of the line, 0 for the second and further parts of one */
export type SourceLine = { no: number; text: string };
export type SourceRow = { old?: SourceLine; now?: SourceLine; same: boolean };

// spaces other than the ordinary one, control and direction characters,
// characters without a shape or without a meaning
const UNSEEN =
  /(?![ \n\t])[\p{Z}\p{C}\p{Default_Ignorable_Code_Point}\u{2800}]/gu;

const UNSEEN_RUN = new RegExp(`(?:${UNSEEN.source})+`, 'gu');

/** so many different ones in a row are written out, the rest is counted */
const MAX_WRITTEN = 20;

/** characters that cannot be seen, in a row: ⟦U+200B⟧, or ⟦U+200B × 3⟧ */
const written = (run: string) => {
  let out = '';
  let groups = 0;
  let rest = 0;
  let last = '';
  let count = 0;
  const end = () => {
    if (!count) return;
    if (++groups > MAX_WRITTEN) {
      rest += count;
      return;
    }
    const code = last.codePointAt(0)!.toString(16).toUpperCase();
    out += `⟦U+${code.padStart(4, '0')}${count > 1 ? ` × ${count}` : ''}⟧`;
  };
  for (const c of run) {
    if (c === last) {
      count++;
      continue;
    }
    end();
    last = c;
    count = 1;
  }
  end();
  return rest ? `${out}⟦后面还有 ${rest} 个看不见的字符，没有逐个写出⟧` : out;
};

/**
 * text with the characters that cannot be seen written as ⟦U+200B⟧, the same
 * one several times in a row as ⟦U+200B × 3⟧
 */
export const visible = (text: string) => text.replace(UNSEEN_RUN, written);

// The rich text editor writes a whole document as one line: it is shown in
// parts that start with these tags.
const BLOCK =
  /(?=<(?:p|h[1-6]|ul|ol|li|table|tbody|tr|t[dh]|div|blockquote|pre|details|summary|figure|hr|img|iframe|video|audio)[\s/>])/i;

export const sourceLines = (source: string): SourceLine[] =>
  source
    .split('\n')
    .flatMap((line, i) =>
      line.split(BLOCK).map((text, part) => ({ no: part ? 0 : i + 1, text })),
    );

/** above this the changed parts are shown one after the other */
const MAX_COMPARED = 16_000_000;

/** pairs the lines of two versions; what is equal stands side by side */
export function diffLines(a: SourceLine[], b: SourceLine[]): SourceRow[] {
  const rows: SourceRow[] = [];
  // by number: long lines that differ at their end are slow to compare
  const known = new Map<string, number>();
  const numbered = ({ text }: SourceLine) => {
    if (!known.has(text)) known.set(text, known.size);
    return known.get(text)!;
  };
  const [as, bs] = [a.map(numbered), b.map(numbered)];
  const equal = (i: number, j: number) => as[i] === bs[j];
  let start = 0;
  let [n, m] = [a.length, b.length];
  while (start < n && start < m && equal(start, start)) start++;
  while (n > start && m > start && equal(n - 1, m - 1)) {
    n--;
    m--;
  }
  const push = (i: number, j: number) =>
    rows.push({ old: a[i], now: b[j], same: true });
  for (let i = 0; i < start; i++) push(i, i);

  // common[i, j]: length of the longest common subsequence from there on
  const width = m - start + 1;
  const size = (n - start + 1) * width;
  const common = size <= MAX_COMPARED ? new Uint16Array(size) : null;
  const at = (i: number, j: number) => (i - start) * width + j - start;
  if (common) {
    for (let i = n - 1; i >= start; i--) {
      for (let j = m - 1; j >= start; j--) {
        common[at(i, j)] = equal(i, j)
          ? common[at(i + 1, j + 1)] + 1
          : Math.max(common[at(i + 1, j)], common[at(i, j + 1)]);
      }
    }
  }
  let [i, j] = [start, start];
  while (i < n || j < m) {
    const [from, to] = [i, j];
    while (i < n || j < m) {
      if (i < n && j < m && common && equal(i, j)) break;
      if (
        j >= m ||
        (i < n && (!common || common[at(i + 1, j)] >= common[at(i, j + 1)]))
      )
        i++;
      else j++;
    }
    for (let k = 0; from + k < i || to + k < j; k++) {
      rows.push({
        old: from + k < i ? a[from + k] : undefined,
        now: to + k < j ? b[to + k] : undefined,
        same: false,
      });
    }
    while (i < n && j < m && common && equal(i, j)) push(i++, j++);
  }
  for (; i < a.length; i++, j++) push(i, j);
  return rows;
}

/** splits text into what it has in common with other at the start, the rest, and at the end */
export function changedPart(text: string, other: string) {
  const max = Math.min(text.length, other.length);
  let start = 0;
  while (start < max && text[start] === other[start]) start++;
  let end = 0;
  while (
    end < max - start &&
    text[text.length - 1 - end] === other[other.length - 1 - end]
  ) {
    end++;
  }
  // not between the two halves of a character
  const half = (i: number, from: number) =>
    (text.charCodeAt(i) & 0xfc00) === from;
  if (start && half(start - 1, 0xd800)) start--;
  if (end && half(text.length - end, 0xdc00)) end--;
  return [
    text.slice(0, start),
    text.slice(start, text.length - end),
    text.slice(text.length - end),
  ];
}

/** what is shown of a line: a part of it, and whether it is marked as changed */
export type ShownLine = {
  no: number;
  parts: [text: string, marked: boolean][];
};
export type ShownRow = {
  old?: ShownLine;
  now?: ShownLine;
  same: boolean;
};

/**
 * Longest line laid out as one. The time a browser needs for a line grows
 * with the square of its length when it changes between fonts all the time
 * (Chinese and Latin letters, the ⟦⟧ above).
 */
const MAX_LINE = 1000;

/** visible(text) in lines of that length; what stands for unseen characters stays whole */
function cutLines(text: string): string[] {
  const lines: string[] = [];
  let line = '';
  const add = (piece: string) => {
    if (line && line.length + piece.length > MAX_LINE) {
      lines.push(line);
      line = '';
    }
    line += piece;
  };
  const addText = (from: number, to: number) => {
    while (from < to) {
      if (line.length >= MAX_LINE) {
        lines.push(line);
        line = '';
      }
      let end = Math.min(to, from + MAX_LINE - line.length);
      // not between the two halves of a character
      if (end < to && (text.charCodeAt(end - 1) & 0xfc00) === 0xd800) end++;
      line += text.slice(from, end);
      from = end;
    }
  };
  let at = 0;
  for (const { 0: run, index } of text.matchAll(UNSEEN_RUN)) {
    addText(at, index);
    add(written(run));
    at = index + run.length;
  }
  addText(at, text.length);
  if (line || lines.length === 0) lines.push(line);
  return lines;
}

/** a row as it is shown: long lines in several parts, of which only the first has a number */
function shownRows({ old, now, same }: SourceRow): ShownRow[] {
  const rows: ShownRow[] = [];
  let first = true;
  const add = (a: string[], b: string[], marked: boolean) => {
    for (let i = 0; i < Math.max(a.length, b.length); i++) {
      const side = (line: SourceLine | undefined, text?: string) =>
        line && (text !== undefined || first)
          ? {
              no: first ? line.no : 0,
              parts: [[text ?? '', marked]] as ShownLine['parts'],
            }
          : undefined;
      rows.push({ old: side(old, a[i]), now: side(now, b[i]), same });
      first = false;
    }
  };
  if (same || !old || !now) {
    add(old ? cutLines(old.text) : [], now ? cutLines(now.text) : [], false);
    return rows;
  }
  const a = changedPart(old.text, now.text);
  const b = changedPart(now.text, old.text);
  const line = ({ no }: SourceLine, parts: string[]): ShownLine => ({
    no,
    parts: parts.map((text, i) => [visible(text), i === 1]),
  });
  const length = ({ parts }: ShownLine) =>
    parts.reduce((sum, [text]) => sum + text.length, 0);
  if (Math.max(old.text.length, now.text.length) <= MAX_LINE) {
    const row = { old: line(old, a), now: line(now, b), same };
    if (Math.max(length(row.old), length(row.now)) <= MAX_LINE) return [row];
  }
  a.forEach((_, i) => {
    if (a[i] || b[i])
      add(a[i] ? cutLines(a[i]) : [], b[i] ? cutLines(b[i]) : [], i === 1);
  });
  return rows;
}

/** rows that are shown together; before that, only how much it is */
export type SourcePage = { rows: ShownRow[]; chars: number; changed: number };

const PAGE_ROWS = 400;
const PAGE_CHARS = 50_000;

/** everything to be shown, in parts that a browser lays out at once */
export function sourcePages(rows: SourceRow[]): SourcePage[] {
  const pages: SourcePage[] = [];
  let page: SourcePage | undefined;
  for (const row of rows) {
    for (const shown of shownRows(row)) {
      if (!page || page.rows.length >= PAGE_ROWS || page.chars >= PAGE_CHARS) {
        page = { rows: [], chars: 0, changed: 0 };
        pages.push(page);
      }
      page.rows.push(shown);
      if (!shown.same) page.changed++;
      for (const side of [shown.old, shown.now])
        side?.parts.forEach(([text]) => (page!.chars += text.length));
    }
  }
  return pages;
}

/** what is shown without being asked for: the beginning and the first changes */
export const pagesShownFirst = (pages: SourcePage[]) =>
  new Set([
    0,
    ...pages.flatMap(({ changed }, i) => (changed ? [i] : [])).slice(0, 2),
  ]);

// Addresses of other sites. Browsers take one or more "/" or "\" after the
// name of the protocol, and none at all. (The name is of limited length: a
// long word would be read again from each of its letters.)
const ADDRESS =
  /(?:[a-z][a-z0-9+.-]{0,30}:)?[\\/]{2,}[^\s<>]+|(?:https?|wss?|ftp|file|data|blob|javascript|vbscript|mailto|tel|sms):[^\s<>]+|www\.[^\s<>]+/gi;

/** the site an address leads to, '' when there is none */
const siteOf = (address: string) => {
  try {
    const url = new URL(address.replace(/^www\./i, 'https://$&'), 'ftp://none');
    return url.host === 'none' ? '' : url.host;
  } catch {
    return '';
  }
};

/** where an address ends when a quote or bracket after it is not part of it */
const ending = (address: string) => {
  let depth = 0;
  for (let i = 0; i < address.length; i++) {
    const c = address[i];
    if (c === '(') depth++;
    if ('"\'`'.includes(c) || (c === ')' && --depth < 0)) {
      return address.slice(0, i);
    }
  }
  return address;
};

const box = () => document.createElement('textarea');

/** undoes one layer of entities, percent encoding and escapes */
const decode = (text: string, entities: HTMLTextAreaElement) => {
  if (text.includes('&')) {
    // a browser leaves line breaks and tabs in an address out
    entities.innerHTML = text.replace(
      /&(?:#0*(?:9|10|13)|#x0*[9ad]|Tab|NewLine)(?:;|(?![\da-z]))/gi,
      '',
    );
    text = entities.value;
  }
  return text
    .replace(/(?:%[\da-f]{2})+/gi, run => {
      try {
        return decodeURIComponent(run);
      } catch {
        return run.replace(/%([0-7][\da-f])/gi, (_, hex) =>
          String.fromCharCode(parseInt(hex, 16)),
        );
      }
    })
    .replace(/\\(?:u\{?0*([\da-f]{2,4})\}?|x([\da-f]{2}))/gi, (_, u, x) =>
      String.fromCharCode(parseInt(u || x, 16)),
    )
    .replace(/\\([!-/:-@[-`{-~])/g, '$1');
};

/**
 * The addresses of other sites a source names, however they are written.
 * Rather one too many: whatever may be read as one counts.
 */
function* externalAddresses(source: string): Generator<void, Set<string>> {
  const found = new Set<string>();
  const entities = box();
  for (const token of source.split(/[\s<>]+/)) {
    const own: string[] = [];
    let text = token;
    for (let layer = 0; layer < 6; layer++) {
      for (const [whole] of text.matchAll(ADDRESS)) {
        const address = ending(whole);
        const list =
          siteOf(whole) === siteOf(address) ? [address] : [address, whole];
        for (const a of list) {
          // already listed as it was written in an outer layer (long ones
          // are only looked for as a whole, the search could take minutes)
          if (
            !own.some(
              seen => seen === a || (a.length < 300 && seen.includes(a)),
            )
          )
            own.push(a);
        }
      }
      yield;
      const next = decode(text, entities);
      if (next === text) break;
      text = next;
    }
    own.forEach(a => found.add(a));
  }
  return found;
}

/** longest part of an address that is listed */
const MAX_ADDRESS = 500;

/**
 * What now names and old does not, with the site when it reads otherwise.
 * links: the addresses the editor reads in now, for those the source has in
 * several parts (browsers leave line breaks and tabs in an address out).
 * Goes through all of both, however little of them is shown; in steps, as it
 * may take seconds.
 */
export function* findNewAddresses(
  old: string,
  now: string,
  links: string[] = [],
): Generator<void, string[]> {
  const known = yield* externalAddresses(old);
  const found = yield* externalAddresses([now, ...links].join('\n'));
  return [...found]
    .filter(a => !known.has(a))
    .map(a => {
      const site = siteOf(a);
      const head = a.slice(0, MAX_ADDRESS);
      const notes = [
        head.length < a.length && `共 ${a.length} 字，只列出开头`,
        !head.includes(site) && `实际是 ${site.slice(0, MAX_ADDRESS)}`,
      ].filter(Boolean);
      return visible(head) + (notes.length ? `（${notes.join('，')}）` : '');
    });
}

/** the same at once */
export const newAddresses = (...from: Parameters<typeof findNewAddresses>) => {
  const search = findNewAddresses(...from);
  let step = search.next();
  while (!step.done) step = search.next();
  return step.value;
};
