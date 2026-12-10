// Converts between the editor's document (Tiptap/ProseMirror JSON) and the protocol's Markdown
// subset. Messages travel as Markdown, so other clients and the server never see editor
// internals; the round trip must preserve exactly what the writer saw.
import type { JSONContent } from '@tiptap/core'
import { parseBlocks, safeHref, type Block, type Inline } from '../markdown'

type MarkName = 'link' | 'bold' | 'italic' | 'strike' | 'code'
const MARK_ORDER: MarkName[] = ['link', 'bold', 'italic', 'strike', 'code']

const open: Record<Exclude<MarkName, 'link'>, string> = { bold: '**', italic: '*', strike: '~~', code: '`' }

// escapeText makes characters that would otherwise start formatting literal.
export function escapeText(text: string, atLineStart: boolean): string {
  let out = text.replace(/([\\`*_~[\]])/g, '\\$1')
  if (atLineStart) out = out.replace(/^(\s*)([>#+-]|\d+[.)])(?=\s|$)/, (_, sp: string, c: string) => `${sp}\\${c}`)
  return out
}

function marksOf(node: JSONContent): Map<MarkName, Record<string, unknown> | undefined> {
  const m = new Map<MarkName, Record<string, unknown> | undefined>()
  for (const mark of node.marks ?? []) {
    if (MARK_ORDER.includes(mark.type as MarkName)) m.set(mark.type as MarkName, mark.attrs)
  }
  return m
}

// inlineToMarkdown serializes a paragraph's children, opening and closing marks as they change
// so adjacent runs with the same formatting share one pair of markers.
function inlineToMarkdown(nodes: JSONContent[] = []): string {
  let out = ''
  const stack: { name: MarkName; attrs?: Record<string, unknown>; start: number }[] = []
  const close = (to: number) => {
    while (stack.length > to) {
      const m = stack.pop()!
      if (m.name === 'link') {
        const href = String(m.attrs?.href ?? '')
        const label = out.slice(m.start)
        // A link whose text is its own address is written bare, as the writer typed it.
        const raw = label.replace(/\\(.)/g, '$1')
        const bare = !!safeHref(raw) && safeHref(raw) === safeHref(href)
        out = out.slice(0, m.start) + (bare ? raw : `[${label}](${href})`)
      } else out += open[m.name]
    }
  }
  let lineStart = true
  for (const node of nodes) {
    if (node.type === 'hardBreak') {
      close(0)
      out += '\n'
      lineStart = true
      continue
    }
    const wanted = node.type === 'text' ? marksOf(node) : new Map<MarkName, Record<string, unknown> | undefined>()
    // Keep the longest prefix of the open stack that is still wanted with the same attributes.
    let keep = 0
    while (keep < stack.length && wanted.has(stack[keep].name) && JSON.stringify(wanted.get(stack[keep].name)) === JSON.stringify(stack[keep].attrs)) keep++
    close(keep)
    for (const name of MARK_ORDER) {
      if (!wanted.has(name) || stack.some((s) => s.name === name)) continue
      if (name === 'link') stack.push({ name, attrs: wanted.get(name), start: out.length })
      else {
        out += open[name]
        stack.push({ name, start: out.length })
      }
    }
    if (node.type === 'mention') out += `@${node.attrs?.id ?? ''}`
    else if (node.type === 'text') {
      const text = node.text ?? ''
      out += wanted.has('code') ? text.replace(/`/g, 'ʹ') : escapeText(text, lineStart)
    }
    lineStart = false
  }
  close(0)
  return out
}

function blockToMarkdown(node: JSONContent): string {
  switch (node.type) {
    case 'paragraph':
      return inlineToMarkdown(node.content)
    case 'codeBlock': {
      const text = (node.content ?? []).map((n) => n.text ?? '').join('')
      return '```' + String(node.attrs?.language ?? '') + '\n' + text + '\n```'
    }
    case 'blockquote':
      return blocksToMarkdown(node.content)
        .split('\n')
        .map((l) => (l ? `> ${l}` : '>'))
        .join('\n')
    case 'bulletList':
    case 'orderedList':
      return (node.content ?? [])
        // An empty item (Enter pressed on the last bullet before sending) is not content.
        .filter((item) => blocksToMarkdown(item.content).trim() !== '')
        .map((item, i) => {
          const marker = node.type === 'bulletList' ? '-' : `${i + 1}.`
          // Our subset has single-level lists; nested content is flattened onto the item's lines.
          const body = blocksToMarkdown(item.content).replace(/\n\n/g, '\n')
          return body
            .split('\n')
            .map((l, j) => (j === 0 ? `${marker} ${l}` : `  ${l}`))
            .join('\n')
        })
        .join('\n')
    case 'horizontalRule':
      return '---'
    default:
      return inlineToMarkdown(node.content)
  }
}

function blocksToMarkdown(nodes: JSONContent[] = []): string {
  return nodes
    .map(blockToMarkdown)
    .join('\n\n')
}

// toMarkdown serializes a document, trimming empty paragraphs at either end.
export function toMarkdown(doc: JSONContent): string {
  return blocksToMarkdown(doc.content).replace(/^\n+|\n+$/g, '').trim()
}

function inlineToNodes(nodes: Inline[], marks: JSONContent['marks'] = []): JSONContent[] {
  return nodes.flatMap((n): JSONContent[] => {
    switch (n.t) {
      case 'text':
        return n.text ? [{ type: 'text', text: n.text, ...(marks.length ? { marks } : {}) }] : []
      case 'code':
        return [{ type: 'text', text: n.text, marks: [...marks, { type: 'code' }] }]
      case 'strong':
        return inlineToNodes(n.children, [...marks, { type: 'bold' }])
      case 'em':
        return inlineToNodes(n.children, [...marks, { type: 'italic' }])
      case 'del':
        return inlineToNodes(n.children, [...marks, { type: 'strike' }])
      case 'link':
        return inlineToNodes(n.children, [...marks, { type: 'link', attrs: { href: n.href } }])
      case 'mention':
        return [{ type: 'mention', attrs: { id: n.name, label: n.name } }]
    }
  })
}

function blockToNode(b: Block): JSONContent {
  switch (b.t) {
    case 'p':
      return { type: 'paragraph', content: b.lines.flatMap((line, i) => (i ? [{ type: 'hardBreak' }, ...inlineToNodes(line)] : inlineToNodes(line))) }
    case 'pre':
      return { type: 'codeBlock', attrs: { language: b.lang || null }, content: b.text ? [{ type: 'text', text: b.text }] : [] }
    case 'quote':
      return { type: 'blockquote', content: b.blocks.map(blockToNode) }
    case 'ul':
    case 'ol':
      return {
        type: b.t === 'ul' ? 'bulletList' : 'orderedList',
        content: b.items.map((it) => ({ type: 'listItem', content: [{ type: 'paragraph', content: inlineToNodes(it) }] })),
      }
    case 'hr':
      return { type: 'horizontalRule' }
  }
}

// fromMarkdown builds an editor document from message text, for editing a sent message.
export function fromMarkdown(text: string): JSONContent {
  const content = parseBlocks(text).map(blockToNode)
  return { type: 'doc', content: content.length ? content : [{ type: 'paragraph' }] }
}
