import { describe, expect, it } from 'vitest'
import type { JSONContent } from '@tiptap/core'
import { parseBlocks } from '../markdown'
import { fromMarkdown, toMarkdown } from './convert'

const p = (...content: JSONContent[]): JSONContent => ({ type: 'paragraph', content })
const t = (text: string, ...marks: string[]): JSONContent => ({ type: 'text', text, ...(marks.length ? { marks: marks.map((type) => ({ type })) } : {}) })
const doc = (...content: JSONContent[]): JSONContent => ({ type: 'doc', content })

describe('editor to Markdown', () => {
  it('serializes marks and shares markers across adjacent runs', () => {
    expect(toMarkdown(doc(p(t('a '), t('bold', 'bold'), t(' and '), t('both', 'bold', 'italic'), t(' '), t('x', 'strike'), t(' '), t('code', 'code'))))).toBe(
      'a **bold** and ***both*** ~~x~~ `code`',
    )
    expect(toMarkdown(doc(p(t('one', 'bold'), t('two', 'bold', 'italic'))))).toBe('**one*two***')
  })

  it('escapes characters the writer typed literally', () => {
    const md = toMarkdown(doc(p(t('2 * 3 = 6, file_name, ~~not struck~~, [x](y)'))))
    expect(md).toBe('2 \\* 3 = 6, file\\_name, \\~\\~not struck\\~\\~, \\[x\\](y)')
    expect(parseBlocks(md)).toEqual([{ t: 'p', lines: [[{ t: 'text', text: '2 * 3 = 6, file_name, ~~not struck~~, [x](y)' }]] }])
    expect(toMarkdown(doc(p(t('- not a list'))))).toBe('\\- not a list')
    expect(toMarkdown(doc(p(t('> not a quote'))))).toBe('\\> not a quote')
  })

  it('serializes links, plain URLs and mentions', () => {
    const link = (text: string, href: string): JSONContent => ({ type: 'text', text, marks: [{ type: 'link', attrs: { href } }] })
    expect(toMarkdown(doc(p(link('docs', 'https://x.example/d'), t(' and '), link('https://y.example', 'https://y.example'))))).toBe(
      '[docs](https://x.example/d) and https://y.example',
    )
    expect(toMarkdown(doc(p(t('hi '), { type: 'mention', attrs: { id: 'bob' } })))).toBe('hi @bob')
  })

  it('serializes blocks', () => {
    const md = toMarkdown(
      doc(
        p(t('line one'), { type: 'hardBreak' }, t('line two')),
        { type: 'blockquote', content: [p(t('quoted'))] },
        { type: 'bulletList', content: [{ type: 'listItem', content: [p(t('a'))] }, { type: 'listItem', content: [p(t('b'))] }] },
        { type: 'orderedList', content: [{ type: 'listItem', content: [p(t('first'))] }] },
        { type: 'codeBlock', attrs: { language: 'go' }, content: [{ type: 'text', text: 'x := *p' }] },
        { type: 'horizontalRule' },
        p(),
      ),
    )
    expect(md).toBe('line one\nline two\n\n> quoted\n\n- a\n- b\n\n1. first\n\n```go\nx := *p\n```\n\n---')
    const emptyItem = { type: 'listItem', content: [p()] }
    expect(toMarkdown(doc({ type: 'bulletList', content: [{ type: 'listItem', content: [p(t('a'))] }, emptyItem] }))).toBe('- a')
  })
})

describe('Markdown round trip', () => {
  const cases = [
    'plain text',
    '**bold** *italic* ~~gone~~ `code`',
    'escaped \\* and \\_ stay literal',
    '[a link](https://example.com/x) and https://example.com',
    'hey @bob',
    'first\nsecond line',
    '> a quote',
    '- one\n- two',
    '1. one\n2. two',
    '```js\nlet a = 1\n```',
    'above\n\n---\n\nbelow',
  ]
  for (const md of cases) {
    it(JSON.stringify(md), () => {
      expect(toMarkdown(fromMarkdown(md))).toBe(md)
    })
  }
})
