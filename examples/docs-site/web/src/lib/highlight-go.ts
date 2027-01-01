export type TokenKind = 'plain' | 'kw' | 'type' | 'str' | 'num' | 'cmt' | 'fn' | 'punct';

export interface CodeToken {
  kind: TokenKind;
  text: string;
}

const GO_KEYWORDS = new Set([
  'break', 'case', 'chan', 'const', 'continue', 'default', 'defer', 'else',
  'fallthrough', 'for', 'func', 'go', 'goto', 'if', 'import', 'interface',
  'map', 'package', 'range', 'return', 'select', 'struct', 'switch', 'type',
  'var',
]);

const GO_LITERALS_AND_BUILTINS = new Set([
  'any', 'append', 'bool', 'byte', 'cap', 'clear', 'close', 'comparable',
  'complex', 'copy', 'delete', 'error', 'false', 'float32', 'float64',
  'int', 'int8', 'int16', 'int32', 'int64', 'iota', 'len', 'make', 'max',
  'min', 'new', 'nil', 'panic', 'print', 'println', 'recover', 'rune',
  'string', 'true', 'uint', 'uint8', 'uint16', 'uint32', 'uint64', 'uintptr',
]);

function pushToken(out: CodeToken[], kind: TokenKind, text: string): void {
  if (!text) return;
  const prev = out[out.length - 1];
  if (prev && prev.kind === kind) {
    prev.text += text;
    return;
  }
  out.push({ kind, text });
}

function isIdentStart(ch: string): boolean {
  return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch === '_';
}

function isIdentPart(ch: string): boolean {
  return isIdentStart(ch) || (ch >= '0' && ch <= '9');
}

function isDigit(ch: string): boolean {
  return ch >= '0' && ch <= '9';
}

function highlightGo(code: string): CodeToken[] {
  const out: CodeToken[] = [];
  let i = 0;

  while (i < code.length) {
    const ch = code[i];
    const next = code[i + 1];

    // Line comment
    if (ch === '/' && next === '/') {
      const end = code.indexOf('\n', i);
      const stop = end === -1 ? code.length : end;
      pushToken(out, 'cmt', code.slice(i, stop));
      i = stop;
      continue;
    }

    // Block comment
    if (ch === '/' && next === '*') {
      const end = code.indexOf('*/', i + 2);
      const stop = end === -1 ? code.length : end + 2;
      pushToken(out, 'cmt', code.slice(i, stop));
      i = stop;
      continue;
    }

    // Raw string literal
    if (ch === '`') {
      const end = code.indexOf('`', i + 1);
      const stop = end === -1 ? code.length : end + 1;
      pushToken(out, 'str', code.slice(i, stop));
      i = stop;
      continue;
    }

    // Interpreted string or rune literal
    if (ch === '"' || ch === "'") {
      const quote = ch;
      let j = i + 1;
      while (j < code.length) {
        if (code[j] === '\\') {
          j += 2;
          continue;
        }
        if (code[j] === quote) {
          j += 1;
          break;
        }
        if (code[j] === '\n') break;
        j += 1;
      }
      pushToken(out, 'str', code.slice(i, j));
      i = j;
      continue;
    }

    // Numbers
    if (isDigit(ch)) {
      let j = i + 1;
      while (j < code.length && /[0-9a-fA-FxXoObB_.]/.test(code[j])) j += 1;
      pushToken(out, 'num', code.slice(i, j));
      i = j;
      continue;
    }

    // Identifiers, keywords, types, and function calls
    if (isIdentStart(ch)) {
      let j = i + 1;
      while (j < code.length && isIdentPart(code[j])) j += 1;
      const word = code.slice(i, j);
      const prevNonSpace = code.slice(0, i).trimEnd().slice(-1);
      const nextChar = code[j];

      if (GO_KEYWORDS.has(word)) {
        pushToken(out, 'kw', word);
      } else if (GO_LITERALS_AND_BUILTINS.has(word)) {
        pushToken(out, 'type', word);
      } else if (nextChar === '(') {
        pushToken(out, 'fn', word);
      } else if (prevNonSpace === '.' && word[0] >= 'A' && word[0] <= 'Z') {
        pushToken(out, 'type', word);
      } else {
        pushToken(out, 'plain', word);
      }
      i = j;
      continue;
    }

    // Punctuation / operators
    if ('{}()[],.;:=+-*/%&|!<>'.includes(ch)) {
      pushToken(out, 'punct', ch);
    } else {
      pushToken(out, 'plain', ch);
    }
    i += 1;
  }

  return out;
}

function highlightShell(code: string): CodeToken[] {
  const out: CodeToken[] = [];
  for (const [idx, line] of code.split('\n').entries()) {
    if (idx > 0) pushToken(out, 'plain', '\n');
    if (/^\s*#/.test(line)) {
      pushToken(out, 'cmt', line);
      continue;
    }
    let i = 0;
    let firstWord = true;
    while (i < line.length) {
      const ch = line[i];
      if (ch === '"' || ch === "'") {
        let j = i + 1;
        while (j < line.length && line[j] !== ch) {
          if (line[j] === '\\' && ch === '"') j += 1;
          j += 1;
        }
        pushToken(out, 'str', line.slice(i, Math.min(j + 1, line.length)));
        i = j + 1;
        continue;
      }
      if (/\s/.test(ch)) {
        pushToken(out, 'plain', ch);
        i += 1;
        continue;
      }
      let j = i;
      while (j < line.length && !/\s/.test(line[j]) && line[j] !== '"' && line[j] !== "'") j += 1;
      const word = line.slice(i, j);
      if (word.startsWith('-')) {
        pushToken(out, 'type', word);
      } else if (word.includes('=')) {
        const eq = word.indexOf('=');
        pushToken(out, 'kw', word.slice(0, eq + 1));
        pushToken(out, 'str', word.slice(eq + 1));
      } else if (firstWord) {
        pushToken(out, 'fn', word);
        firstWord = false;
      } else {
        pushToken(out, 'plain', word);
      }
      i = j;
    }
  }
  return out;
}

function highlightJson(code: string): CodeToken[] {
  const out: CodeToken[] = [];
  let i = 0;
  while (i < code.length) {
    const ch = code[i];
    if (ch === '"') {
      let j = i + 1;
      while (j < code.length) {
        if (code[j] === '\\') {
          j += 2;
          continue;
        }
        if (code[j] === '"') {
          j += 1;
          break;
        }
        j += 1;
      }
      const literal = code.slice(i, j);
      const rest = code.slice(j).trimStart();
      pushToken(out, rest.startsWith(':') ? 'kw' : 'str', literal);
      i = j;
      continue;
    }
    if (ch === '-' || isDigit(ch)) {
      let j = i + 1;
      while (j < code.length && /[0-9.eE+-]/.test(code[j])) j += 1;
      pushToken(out, 'num', code.slice(i, j));
      i = j;
      continue;
    }
    if (isIdentStart(ch)) {
      let j = i + 1;
      while (j < code.length && isIdentPart(code[j])) j += 1;
      const word = code.slice(i, j);
      pushToken(out, word === 'true' || word === 'false' || word === 'null' ? 'type' : 'plain', word);
      i = j;
      continue;
    }
    pushToken(out, '{}[],:'.includes(ch) ? 'punct' : 'plain', ch);
    i += 1;
  }
  return out;
}

/** Tokenize fenced code blocks deterministically without external dependencies. */
export function highlightCode(code: string, lang: string): CodeToken[] {
  const normalized = lang.toLowerCase();
  if (normalized === 'go' || normalized === 'golang') return highlightGo(code);
  if (normalized === 'sh' || normalized === 'bash' || normalized === 'shell') return highlightShell(code);
  if (normalized === 'json') return highlightJson(code);
  return [{ kind: 'plain', text: code }];
}
