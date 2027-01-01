export type InlineNode =
  | { type: 'text'; value: string }
  | { type: 'code'; value: string }
  | { type: 'strong'; children: InlineNode[] }
  | { type: 'em'; children: InlineNode[] }
  | { type: 'link'; href: string; children: InlineNode[] };

export interface HeadingInfo {
  level: 1 | 2 | 3;
  id: string;
  text: string;
}

export type BlockNode =
  | { type: 'heading'; level: 1 | 2 | 3; id: string; text: string; children: InlineNode[] }
  | { type: 'paragraph'; children: InlineNode[] }
  | { type: 'code'; lang: string; title?: string; value: string }
  | { type: 'list'; ordered: boolean; items: InlineNode[][] }
  | { type: 'blockquote'; kind?: 'note' | 'tip'; children: BlockNode[] }
  | { type: 'table'; headers: InlineNode[][]; rows: InlineNode[][][] }
  | { type: 'hr' };

export interface ParsedDocument {
  blocks: BlockNode[];
  headings: HeadingInfo[];
}

function slugify(text: string): string {
  const base = text
    .toLowerCase()
    .replace(/`([^`]*)`/g, '$1')
    .replace(/[^a-z0-9\s-]/g, '')
    .trim()
    .replace(/[\s_-]+/g, '-');
  return base || 'section';
}

function plainText(nodes: InlineNode[]): string {
  return nodes
    .map((node) => {
      if (node.type === 'text' || node.type === 'code') return node.value;
      return plainText(node.children);
    })
    .join('');
}

function isSafeHref(href: string): boolean {
  const trimmed = href.trim();
  if (!trimmed) return false;
  if (trimmed.startsWith('/') || trimmed.startsWith('#') || trimmed.startsWith('./') || trimmed.startsWith('../')) {
    return true;
  }
  return /^(https?:|mailto:)/i.test(trimmed);
}

function parseInline(input: string): InlineNode[] {
  const nodes: InlineNode[] = [];
  let buffer = '';
  let i = 0;

  const flush = () => {
    if (buffer) {
      nodes.push({ type: 'text', value: buffer });
      buffer = '';
    }
  };

  while (i < input.length) {
    const ch = input[i];

    // Escaped character
    if (ch === '\\' && i + 1 < input.length) {
      buffer += input[i + 1];
      i += 2;
      continue;
    }

    // Inline code span
    if (ch === '`') {
      const end = input.indexOf('`', i + 1);
      if (end > i) {
        flush();
        nodes.push({ type: 'code', value: input.slice(i + 1, end) });
        i = end + 1;
        continue;
      }
    }

    // Bold (**...**)
    if (ch === '*' && input[i + 1] === '*') {
      const end = input.indexOf('**', i + 2);
      if (end > i + 2) {
        flush();
        nodes.push({ type: 'strong', children: parseInline(input.slice(i + 2, end)) });
        i = end + 2;
        continue;
      }
    }

    // Italic (*...*)
    if (ch === '*') {
      const end = input.indexOf('*', i + 1);
      if (end > i + 1 && input[i + 1] !== ' ') {
        flush();
        nodes.push({ type: 'em', children: parseInline(input.slice(i + 1, end)) });
        i = end + 1;
        continue;
      }
    }

    // Link ([label](href))
    if (ch === '[') {
      const labelEnd = input.indexOf(']', i + 1);
      if (labelEnd > i + 1 && input[labelEnd + 1] === '(') {
        const hrefEnd = input.indexOf(')', labelEnd + 2);
        if (hrefEnd > labelEnd + 2) {
          const label = input.slice(i + 1, labelEnd);
          const href = input.slice(labelEnd + 2, hrefEnd).trim();
          if (isSafeHref(href)) {
            flush();
            nodes.push({ type: 'link', href, children: parseInline(label) });
            i = hrefEnd + 1;
            continue;
          }
        }
      }
    }

    buffer += ch;
    i += 1;
  }

  flush();
  return nodes;
}

function splitTableRow(line: string): string[] {
  const trimmed = line.trim().replace(/^\|/, '').replace(/\|$/, '');
  return trimmed.split('|').map((cell) => cell.trim());
}

function isTableSeparator(line: string): boolean {
  const cells = splitTableRow(line);
  return cells.length > 0 && cells.every((cell) => /^:?-{3,}:?$/.test(cell));
}

function parseFenceInfo(raw: string): { lang: string; title?: string } {
  const info = raw.trim();
  if (!info) return { lang: 'text' };
  const langMatch = /^([a-zA-Z0-9_+-]+)/.exec(info);
  const lang = langMatch ? langMatch[1].toLowerCase() : 'text';
  const titleMatch = /\btitle="([^"]+)"/.exec(info) ?? /\btitle='([^']+)'/.exec(info);
  return titleMatch ? { lang, title: titleMatch[1] } : { lang };
}

function parseBlocks(lines: string[], usedIds: Map<string, number>, headings: HeadingInfo[]): BlockNode[] {
  const blocks: BlockNode[] = [];
  let i = 0;

  while (i < lines.length) {
    const line = lines[i];

    // Blank line
    if (!line.trim()) {
      i += 1;
      continue;
    }

    // Horizontal rule
    if (/^\s*(?:-{3,}|\*{3,}|_{3,})\s*$/.test(line)) {
      blocks.push({ type: 'hr' });
      i += 1;
      continue;
    }

    // Fenced code block
    const fence = /^```(.*)$/.exec(line.trim());
    if (fence) {
      const { lang, title } = parseFenceInfo(fence[1]);
      const codeLines: string[] = [];
      i += 1;
      while (i < lines.length && !/^```\s*$/.test(lines[i].trim())) {
        codeLines.push(lines[i]);
        i += 1;
      }
      if (i < lines.length) i += 1; // consume closing fence
      blocks.push({ type: 'code', lang, title, value: codeLines.join('\n') });
      continue;
    }

    // Heading (h1 - h3)
    const headingMatch = /^(#{1,3})\s+(.+?)\s*#*\s*$/.exec(line);
    if (headingMatch) {
      const level = headingMatch[1].length as 1 | 2 | 3;
      const children = parseInline(headingMatch[2]);
      const text = plainText(children);
      const baseId = slugify(text);
      const count = usedIds.get(baseId) ?? 0;
      usedIds.set(baseId, count + 1);
      const id = count === 0 ? baseId : `${baseId}-${count + 1}`;
      headings.push({ level, id, text });
      blocks.push({ type: 'heading', level, id, text, children });
      i += 1;
      continue;
    }

    // Blockquote / callout
    if (line.trimStart().startsWith('>')) {
      const quoteLines: string[] = [];
      while (i < lines.length && lines[i].trimStart().startsWith('>')) {
        quoteLines.push(lines[i].trimStart().replace(/^>\s?/, ''));
        i += 1;
      }
      let kind: 'note' | 'tip' | undefined;
      if (quoteLines.length > 0) {
        if (/^Note:\s+/i.test(quoteLines[0])) {
          kind = 'note';
          quoteLines[0] = quoteLines[0].replace(/^Note:\s+/i, '');
        } else if (/^Tip:\s+/i.test(quoteLines[0])) {
          kind = 'tip';
          quoteLines[0] = quoteLines[0].replace(/^Tip:\s+/i, '');
        }
      }
      blocks.push({
        type: 'blockquote',
        kind,
        children: parseBlocks(quoteLines, usedIds, []),
      });
      continue;
    }

    // Table
    if (line.includes('|') && i + 1 < lines.length && isTableSeparator(lines[i + 1])) {
      const headers = splitTableRow(line).map(parseInline);
      i += 2;
      const rows: InlineNode[][][] = [];
      while (i < lines.length && lines[i].trim() && lines[i].includes('|')) {
        rows.push(splitTableRow(lines[i]).map(parseInline));
        i += 1;
      }
      blocks.push({ type: 'table', headers, rows });
      continue;
    }

    // Unordered list
    if (/^\s*[-*]\s+/.test(line)) {
      const items: InlineNode[][] = [];
      while (i < lines.length && /^\s*[-*]\s+/.test(lines[i])) {
        items.push(parseInline(lines[i].replace(/^\s*[-*]\s+/, '').trim()));
        i += 1;
      }
      blocks.push({ type: 'list', ordered: false, items });
      continue;
    }

    // Ordered list
    if (/^\s*\d+\.\s+/.test(line)) {
      const items: InlineNode[][] = [];
      while (i < lines.length && /^\s*\d+\.\s+/.test(lines[i])) {
        items.push(parseInline(lines[i].replace(/^\s*\d+\.\s+/, '').trim()));
        i += 1;
      }
      blocks.push({ type: 'list', ordered: true, items });
      continue;
    }

    // Paragraph
    const paragraphLines: string[] = [];
    while (
      i < lines.length &&
      lines[i].trim() &&
      !/^```/.test(lines[i].trim()) &&
      !/^#{1,3}\s+/.test(lines[i]) &&
      !lines[i].trimStart().startsWith('>') &&
      !/^\s*[-*]\s+/.test(lines[i]) &&
      !/^\s*\d+\.\s+/.test(lines[i]) &&
      !/^\s*(?:-{3,}|\*{3,}|_{3,})\s*$/.test(lines[i])
    ) {
      paragraphLines.push(lines[i].trim());
      i += 1;
    }
    blocks.push({ type: 'paragraph', children: parseInline(paragraphLines.join(' ')) });
  }

  return blocks;
}

/** Parse Markdown into typed AST blocks and heading metadata (zero HTML injection). */
export function parseMarkdown(source: string): ParsedDocument {
  const normalized = source.replace(/\r\n?/g, '\n');
  const lines = normalized.split('\n');
  const usedIds = new Map<string, number>();
  const headings: HeadingInfo[] = [];
  const blocks = parseBlocks(lines, usedIds, headings);
  return { blocks, headings };
}
