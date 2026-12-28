<script lang="ts">
import { defineComponent, h, type PropType, type VNodeChild } from "vue";
import IssueLink from "./IssueLink.vue";

export type InlineToken =
  | { type: "text"; value: string }
  | { type: "code"; value: string }
  | { type: "strong"; children: InlineToken[] }
  | { type: "em"; children: InlineToken[] }
  | { type: "issue"; token: string };

export type BlockToken =
  | { type: "code"; lang: string; code: string }
  | { type: "heading"; level: 3 | 4; children: InlineToken[] }
  | { type: "ul"; items: InlineToken[][] }
  | { type: "ol"; items: InlineToken[][] }
  | { type: "blockquote"; paragraphs: InlineToken[][] }
  | { type: "paragraph"; children: InlineToken[] };

function isWordChar(ch: string | undefined): boolean {
  if (!ch) return false;
  const code = ch.charCodeAt(0);
  return (
    (code >= 48 && code <= 57) ||
    (code >= 65 && code <= 90) ||
    (code >= 97 && code <= 122) ||
    code === 95
  );
}

function isDigit(ch: string | undefined): boolean {
  if (!ch) return false;
  const code = ch.charCodeAt(0);
  return code >= 48 && code <= 57;
}

function matchIssueToken(text: string, start: number): string | null {
  if (isWordChar(text[start - 1])) return null;
  if (!text.startsWith("ISSUE-", start)) return null;
  const firstDigitIdx = start + 6;
  const firstDigit = text[firstDigitIdx];
  if (!firstDigit || firstDigit < "1" || firstDigit > "9") return null;
  let end = firstDigitIdx + 1;
  while (end < text.length && isDigit(text[end])) {
    end += 1;
  }
  if (isWordChar(text[end])) return null;
  return text.slice(start, end);
}

function findCodeSpanEnd(
  text: string,
  from: number,
  tickLen: number,
): number {
  let pos = from;
  while (pos < text.length) {
    const idx = text.indexOf("`", pos);
    if (idx < 0) return -1;
    let runEnd = idx;
    while (runEnd < text.length && text[runEnd] === "`") {
      runEnd += 1;
    }
    if (runEnd - idx === tickLen) {
      return idx;
    }
    pos = runEnd;
  }
  return -1;
}

function findClosingDelimiter(
  text: string,
  from: number,
  delim: "**" | "*",
): number {
  let pos = from;
  while (pos < text.length) {
    const ch = text[pos];
    if (ch === "`") {
      let tickEnd = pos;
      while (tickEnd < text.length && text[tickEnd] === "`") {
        tickEnd += 1;
      }
      const closeTick = findCodeSpanEnd(text, tickEnd, tickEnd - pos);
      if (closeTick >= 0) {
        pos = closeTick + (tickEnd - pos);
        continue;
      }
      pos = tickEnd;
      continue;
    }
    if (delim === "**") {
      if (text.startsWith("**", pos)) {
        const prev = text[pos - 1];
        if (pos > from && prev && !/\s/.test(prev)) {
          return pos;
        }
        pos += 2;
        continue;
      }
    } else if (ch === "*") {
      const next = text[pos + 1];
      const prev = text[pos - 1];
      if (next === "*") {
        // Skip bold delimiter pair while searching for single italic '*'.
        pos += 2;
        continue;
      }
      if (pos > from && prev && !/\s/.test(prev)) {
        return pos;
      }
    }
    pos += 1;
  }
  return -1;
}

export function tokenizeInline(
  text: string,
  allowStrong = true,
  allowEm = true,
): InlineToken[] {
  const tokens: InlineToken[] = [];
  let buf = "";
  let strongExhausted = !allowStrong;
  let emExhausted = !allowEm;

  const flushText = () => {
    if (buf) {
      tokens.push({ type: "text", value: buf });
      buf = "";
    }
  };

  let i = 0;
  while (i < text.length) {
    const ch = text[i]!;

    // Inline code span: literal text, zero issue autolinking inside.
    if (ch === "`") {
      let tickEnd = i;
      while (tickEnd < text.length && text[tickEnd] === "`") {
        tickEnd += 1;
      }
      const tickLen = tickEnd - i;
      const closeIdx = findCodeSpanEnd(text, tickEnd, tickLen);
      if (closeIdx >= 0) {
        flushText();
        tokens.push({ type: "code", value: text.slice(tickEnd, closeIdx) });
        i = closeIdx + tickLen;
        continue;
      }
      buf += text.slice(i, tickEnd);
      i = tickEnd;
      continue;
    }

    // Bold (**text**).
    if (!strongExhausted && ch === "*" && text[i + 1] === "*") {
      const next = text[i + 2];
      if (next && !/\s/.test(next)) {
        const closeIdx = findClosingDelimiter(text, i + 2, "**");
        if (closeIdx > i + 2) {
          flushText();
          const inner = text.slice(i + 2, closeIdx);
          tokens.push({
            type: "strong",
            children: tokenizeInline(inner, false, allowEm),
          });
          i = closeIdx + 2;
          continue;
        }
        strongExhausted = true;
      }
      buf += "**";
      i += 2;
      continue;
    }

    // Italic (*text*).
    if (!emExhausted && ch === "*" && text[i + 1] !== "*") {
      const next = text[i + 1];
      if (next && !/\s/.test(next)) {
        const closeIdx = findClosingDelimiter(text, i + 1, "*");
        if (closeIdx > i + 1) {
          flushText();
          const inner = text.slice(i + 1, closeIdx);
          tokens.push({
            type: "em",
            children: tokenizeInline(inner, allowStrong, false),
          });
          i = closeIdx + 1;
          continue;
        }
        emExhausted = true;
      }
      buf += "*";
      i += 1;
      continue;
    }

    // Issue autolink (\bISSUE-[1-9][0-9]*\b).
    if (ch === "I") {
      const issueToken = matchIssueToken(text, i);
      if (issueToken) {
        flushText();
        tokens.push({ type: "issue", token: issueToken });
        i += issueToken.length;
        continue;
      }
    }

    buf += ch;
    i += 1;
  }

  flushText();
  return tokens;
}

function parseFenceOpen(line: string): { len: number; lang: string } | null {
  let i = 0;
  while (i < line.length && i < 3 && line[i] === " ") i += 1;
  if (line[i] !== "`") return null;
  let end = i;
  while (end < line.length && line[end] === "`") end += 1;
  const len = end - i;
  if (len < 3) return null;
  const info = line.slice(end).trim();
  if (info.includes("`")) return null;
  const lang = info.split(/\s+/)[0] ?? "";
  return { len, lang };
}

function isFenceClose(line: string, minLen: number): boolean {
  let i = 0;
  while (i < line.length && i < 3 && line[i] === " ") i += 1;
  if (line[i] !== "`") return false;
  let end = i;
  while (end < line.length && line[end] === "`") end += 1;
  if (end - i < minLen) return false;
  return line.slice(end).trim().length === 0;
}

function parseHeadingLine(
  line: string,
): { level: 3 | 4; text: string } | null {
  let i = 0;
  while (i < line.length && i < 3 && line[i] === " ") i += 1;
  let end = i;
  while (end < line.length && line[end] === "#") end += 1;
  const count = end - i;
  if (count < 1 || count > 6) return null;
  if (line[end] !== " " && line[end] !== "\t") return null;
  const content = line.slice(end + 1).trim();
  if (!content) return null;
  return { level: count <= 3 ? 3 : 4, text: content };
}

function parseUnorderedItem(line: string): string | null {
  const trimmed = line.trimStart();
  if (line.length - trimmed.length > 3) return null;
  const first = trimmed[0];
  if (
    (first === "-" || first === "*" || first === "+") &&
    (trimmed[1] === " " || trimmed[1] === "\t")
  ) {
    return trimmed.slice(2);
  }
  return null;
}

function parseOrderedItem(line: string): string | null {
  const trimmed = line.trimStart();
  if (line.length - trimmed.length > 3) return null;
  let i = 0;
  while (i < trimmed.length && i < 9 && isDigit(trimmed[i])) i += 1;
  if (i === 0) return null;
  if (
    trimmed[i] === "." &&
    (trimmed[i + 1] === " " || trimmed[i + 1] === "\t")
  ) {
    return trimmed.slice(i + 2);
  }
  return null;
}

function parseBlockquoteLine(line: string): string | null {
  let i = 0;
  while (i < line.length && i < 3 && line[i] === " ") i += 1;
  if (line[i] !== ">") return null;
  const rest = line.slice(i + 1);
  return rest.startsWith(" ") ? rest.slice(1) : rest;
}

function isBlockStarter(line: string): boolean {
  return (
    parseFenceOpen(line) !== null ||
    parseHeadingLine(line) !== null ||
    parseUnorderedItem(line) !== null ||
    parseOrderedItem(line) !== null ||
    parseBlockquoteLine(line) !== null
  );
}

export function tokenizeBlocks(source: string): BlockToken[] {
  const normalized = source.replace(/\r\n?/g, "\n");
  const lines = normalized.split("\n");
  const blocks: BlockToken[] = [];
  let i = 0;

  while (i < lines.length) {
    const line = lines[i]!;

    if (!line.trim()) {
      i += 1;
      continue;
    }

    // Fenced code block.
    const fence = parseFenceOpen(line);
    if (fence) {
      const codeLines: string[] = [];
      i += 1;
      while (i < lines.length) {
        const current = lines[i]!;
        if (isFenceClose(current, fence.len)) {
          i += 1;
          break;
        }
        codeLines.push(current);
        i += 1;
      }
      blocks.push({
        type: "code",
        lang: fence.lang,
        code: codeLines.join("\n"),
      });
      continue;
    }

    // Heading scoped below section h2.
    const heading = parseHeadingLine(line);
    if (heading) {
      blocks.push({
        type: "heading",
        level: heading.level,
        children: tokenizeInline(heading.text),
      });
      i += 1;
      continue;
    }

    // Unordered list.
    const ulFirst = parseUnorderedItem(line);
    if (ulFirst !== null) {
      const items: InlineToken[][] = [tokenizeInline(ulFirst)];
      i += 1;
      while (i < lines.length) {
        const nextItem = parseUnorderedItem(lines[i]!);
        if (nextItem === null) break;
        items.push(tokenizeInline(nextItem));
        i += 1;
      }
      blocks.push({ type: "ul", items });
      continue;
    }

    // Ordered list.
    const olFirst = parseOrderedItem(line);
    if (olFirst !== null) {
      const items: InlineToken[][] = [tokenizeInline(olFirst)];
      i += 1;
      while (i < lines.length) {
        const nextItem = parseOrderedItem(lines[i]!);
        if (nextItem === null) break;
        items.push(tokenizeInline(nextItem));
        i += 1;
      }
      blocks.push({ type: "ol", items });
      continue;
    }

    // Blockquote.
    const quoteFirst = parseBlockquoteLine(line);
    if (quoteFirst !== null) {
      const quoteLines: string[] = [quoteFirst];
      i += 1;
      while (i < lines.length) {
        const nextQuote = parseBlockquoteLine(lines[i]!);
        if (nextQuote === null) break;
        quoteLines.push(nextQuote);
        i += 1;
      }
      const paragraphs: InlineToken[][] = [];
      let currentPara: string[] = [];
      for (const qLine of quoteLines) {
        if (!qLine.trim()) {
          if (currentPara.length > 0) {
            paragraphs.push(tokenizeInline(currentPara.join("\n")));
            currentPara = [];
          }
        } else {
          currentPara.push(qLine);
        }
      }
      if (currentPara.length > 0) {
        paragraphs.push(tokenizeInline(currentPara.join("\n")));
      }
      blocks.push({ type: "blockquote", paragraphs });
      continue;
    }

    // Paragraph.
    const paraLines: string[] = [line];
    i += 1;
    while (i < lines.length) {
      const next = lines[i]!;
      if (!next.trim() || isBlockStarter(next)) break;
      paraLines.push(next);
      i += 1;
    }
    blocks.push({
      type: "paragraph",
      children: tokenizeInline(paraLines.join("\n")),
    });
  }

  return blocks;
}

function renderInlineNodes(tokens: readonly InlineToken[]): VNodeChild[] {
  return tokens.map((token, idx) => {
    switch (token.type) {
      case "text":
        return token.value;
      case "code":
        return h("code", { key: idx, class: "md-inline-code" }, token.value);
      case "strong":
        return h("strong", { key: idx }, renderInlineNodes(token.children));
      case "em":
        return h("em", { key: idx }, renderInlineNodes(token.children));
      case "issue":
        return h(IssueLink, {
          key: idx,
          displayId: token.token,
          id: token.token,
        });
    }
  });
}

const MarkdownInline = defineComponent({
  name: "MarkdownInline",
  props: {
    tokens: {
      type: Array as PropType<readonly InlineToken[]>,
      required: true,
    },
  },
  setup(props) {
    return () => renderInlineNodes(props.tokens);
  },
});
</script>

<script setup lang="ts">
import { computed } from "vue";
import CopyButton from "./CopyButton.vue";

const props = withDefaults(
  defineProps<{
    content: string;
    compact?: boolean;
  }>(),
  {
    compact: false,
  },
);

const blocks = computed(() => tokenizeBlocks(props.content ?? ""));
</script>

<template>
  <div class="md-prose" :class="{ compact }" data-markdown-prose>
    <template v-for="(block, index) in blocks" :key="index">
      <div
        v-if="block.type === 'code'"
        class="md-code-block"
        data-code-block
      >
        <div class="md-code-bar">
          <span v-if="block.lang" class="md-code-lang" data-code-lang>{{
            block.lang
          }}</span>
          <span v-else class="md-code-lang md-code-lang-empty" aria-hidden="true"
            >Code</span
          >
          <CopyButton
            :text="block.code"
            label="Copy code block"
            :compact="true"
            :target-key="index"
          />
        </div>
        <pre class="md-pre"><code>{{ block.code }}</code></pre>
      </div>
      <h3 v-else-if="block.type === 'heading' && block.level === 3" class="md-h3">
        <MarkdownInline :tokens="block.children" />
      </h3>
      <h4 v-else-if="block.type === 'heading'" class="md-h4">
        <MarkdownInline :tokens="block.children" />
      </h4>
      <ul v-else-if="block.type === 'ul'" class="md-list">
        <li v-for="(item, itemIdx) in block.items" :key="itemIdx">
          <MarkdownInline :tokens="item" />
        </li>
      </ul>
      <ol v-else-if="block.type === 'ol'" class="md-list">
        <li v-for="(item, itemIdx) in block.items" :key="itemIdx">
          <MarkdownInline :tokens="item" />
        </li>
      </ol>
      <blockquote v-else-if="block.type === 'blockquote'" class="md-quote">
        <p
          v-for="(para, paraIdx) in block.paragraphs"
          :key="paraIdx"
          class="md-paragraph"
        >
          <MarkdownInline :tokens="para" />
        </p>
      </blockquote>
      <p v-else class="md-paragraph">
        <MarkdownInline :tokens="block.children" />
      </p>
    </template>
  </div>
</template>

<style scoped>
.md-prose {
  display: grid;
  gap: var(--s3);
  min-width: 0;
  max-width: 100%;
  color: var(--ink);
  font: var(--body);
  overflow-wrap: anywhere;
}
.md-prose.compact {
  gap: var(--s2);
  font: var(--small);
}
.md-paragraph {
  margin: 0;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  min-width: 0;
}
.md-h3 {
  margin: var(--s2) 0 0;
  font: var(--heading);
  font-size: 15px;
  color: var(--ink);
  overflow-wrap: anywhere;
}
.md-h4 {
  margin: var(--s1) 0 0;
  font: var(--body);
  font-weight: 600;
  color: var(--ink);
  overflow-wrap: anywhere;
}
.md-prose.compact .md-h3 {
  font-size: 13px;
  font-weight: 600;
}
.md-prose.compact .md-h4 {
  font-size: 12px;
  font-weight: 600;
}
.md-prose > :first-child {
  margin-top: 0;
}
.md-list {
  margin: 0;
  padding-left: var(--s5);
  display: grid;
  gap: var(--s1);
  min-width: 0;
}
.md-list li {
  overflow-wrap: anywhere;
}
.md-quote {
  margin: 0;
  padding: var(--s2) var(--s3);
  border-left: 3px solid var(--accent);
  background: var(--subtle);
  border-radius: 0 var(--control) var(--control) 0;
  color: var(--ink);
  display: grid;
  gap: var(--s1);
  min-width: 0;
}
.md-inline-code {
  font: var(--code);
  padding: 1px 5px;
  border: 1px solid var(--line);
  border-radius: 4px;
  background: var(--subtle);
  color: var(--ink);
  overflow-wrap: anywhere;
}
.md-code-block {
  min-width: 0;
  max-width: 100%;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--subtle);
  overflow: hidden;
}
.md-code-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--s2);
  padding: 4px var(--s2) 4px var(--s3);
  background: var(--panel);
  border-bottom: 1px solid var(--line);
}
.md-code-lang {
  font: var(--code);
  color: var(--muted);
  text-transform: lowercase;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.md-code-lang-empty {
  text-transform: none;
}
.md-pre {
  margin: 0;
  padding: var(--s3);
  overflow-x: auto;
  max-width: 100%;
  font: var(--code);
  color: var(--ink);
  background: var(--subtle);
  white-space: pre;
  tab-size: 2;
}
.md-pre code {
  font: inherit;
  color: inherit;
}
</style>
