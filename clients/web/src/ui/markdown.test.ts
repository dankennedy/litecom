import { describe, expect, it } from 'vitest'
import { parseBlocks, parseInline } from './markdown'

describe('markdown', () => {
  it('parses inline formatting', () => {
    expect(parseInline('a **b** *c* _d_ ~~e~~ `f`')).toEqual([
      { t: 'text', text: 'a ' },
      { t: 'strong', children: [{ t: 'text', text: 'b' }] },
      { t: 'text', text: ' ' },
      { t: 'em', children: [{ t: 'text', text: 'c' }] },
      { t: 'text', text: ' ' },
      { t: 'em', children: [{ t: 'text', text: 'd' }] },
      { t: 'text', text: ' ' },
      { t: 'del', children: [{ t: 'text', text: 'e' }] },
      { t: 'text', text: ' ' },
      { t: 'code', text: 'f' },
    ])
  })

  it('keeps code literal', () => {
    expect(parseInline('`**not bold** <b>`')).toEqual([{ t: 'code', text: '**not bold** <b>' }])
  })

  it('only links http, https and mailto', () => {
    expect(parseInline('[x](javascript:alert(1))')).toEqual([{ t: 'text', text: '[x](javascript:alert(1))' }])
    expect(parseInline('[site](https://example.com/a)')).toEqual([{ t: 'link', href: 'https://example.com/a', children: [{ t: 'text', text: 'site' }] }])
    expect(parseInline('see https://example.com/x.')).toEqual([
      { t: 'text', text: 'see ' },
      { t: 'link', href: 'https://example.com/x', children: [{ t: 'text', text: 'https://example.com/x' }] },
      { t: 'text', text: '.' },
    ])
  })

  it('treats markup as text', () => {
    expect(parseInline('<img src=x onerror=alert(1)>')).toEqual([{ t: 'text', text: '<img src=x onerror=alert(1)>' }])
  })

  it('finds mentions but not email addresses, and maps shortcodes', () => {
    expect(parseInline('hi @Bob, mail me@example.com :tada:')).toEqual([
      { t: 'text', text: 'hi ' },
      { t: 'mention', name: 'bob' },
      { t: 'text', text: ', mail me@example.com 🎉' },
    ])
  })

  it('honours backslash escapes and dividers', () => {
    expect(parseInline('\\*not em\\* \\@bob')).toEqual([{ t: 'text', text: '*not em* @bob' }])
    expect(parseBlocks('a\n---\nb')).toEqual([
      { t: 'p', lines: [[{ t: 'text', text: 'a' }]] },
      { t: 'hr' },
      { t: 'p', lines: [[{ t: 'text', text: 'b' }]] },
    ])
  })

  it('parses blocks', () => {
    expect(parseBlocks('line one\nline two\n\n> quoted\n- a\n- b\n```js\nlet x = 1\n```')).toEqual([
      { t: 'p', lines: [[{ t: 'text', text: 'line one' }], [{ t: 'text', text: 'line two' }]] },
      { t: 'quote', blocks: [{ t: 'p', lines: [[{ t: 'text', text: 'quoted' }]] }] },
      { t: 'ul', items: [[{ t: 'text', text: 'a' }], [{ t: 'text', text: 'b' }]] },
      { t: 'pre', lang: 'js', text: 'let x = 1' },
    ])
  })
})
