// Parses the protocol's markdown subset (protocol/README.md) into a small tree that components
// render as Vue elements. Nothing is ever turned into HTML strings, so message text cannot
// inject markup; links are limited to http, https and mailto.

export type Inline =
  | { t: 'text'; text: string }
  | { t: 'code'; text: string }
  | { t: 'strong' | 'em' | 'del'; children: Inline[] }
  | { t: 'link'; href: string; children: Inline[] }
  | { t: 'mention'; name: string }

export type Block =
  | { t: 'p'; lines: Inline[][] }
  | { t: 'pre'; lang: string; text: string }
  | { t: 'quote'; blocks: Block[] }
  | { t: 'ul' | 'ol'; items: Inline[][] }
  | { t: 'hr' }

const emoji: Record<string, string> = {
  '+1': '👍', thumbsup: '👍', thumbs_up: '👍', '-1': '👎', smile: '😄', grin: '😁', joy: '😂', wink: '😉',
  heart: '❤️', tada: '🎉', wave: '👋', fire: '🔥', eyes: '👀', rocket: '🚀', check: '✅', x: '❌',
  warning: '⚠️', thinking: '🤔', pray: '🙏', clap: '👏', ok_hand: '👌', 100: '💯', sob: '😭', sweat_smile: '😅',
}

// shortcode returns the emoji for ":name:", or the input unchanged.
export function shortcode(s: string): string {
  const m = /^:([a-z0-9_+-]+):$/.exec(s)
  return (m && emoji[m[1]]) || s
}

export function safeHref(url: string): string | null {
  try {
    const u = new URL(url)
    return ['http:', 'https:', 'mailto:'].includes(u.protocol) ? u.href : null
  } catch {
    return null
  }
}

// Characters a backslash makes literal, so text can contain them without becoming formatting.
export const ESCAPABLE = '\\`*_~[]()>#+-.!|@:'

const inlineRules: { re: RegExp; make: (m: RegExpExecArray) => Inline }[] = [
  { re: /\\([\\`*_~[\]()>#+\-.!|@:])/, make: (m) => ({ t: 'text', text: m[1] }) },
  { re: /`([^`\n]+)`/, make: (m) => ({ t: 'code', text: m[1] }) },
  { re: /\*\*(?=\S)([\s\S]*?\S)\*\*/, make: (m) => ({ t: 'strong', children: parseInline(m[1]) }) },
  { re: /~~(?=\S)([\s\S]*?\S)~~/, make: (m) => ({ t: 'del', children: parseInline(m[1]) }) },
  { re: /(?<![\w*])\*(?=\S)([^*\n]*?\S)\*(?![\w*])/, make: (m) => ({ t: 'em', children: parseInline(m[1]) }) },
  { re: /(?<!\w)_(?=\S)([^_\n]*?\S)_(?!\w)/, make: (m) => ({ t: 'em', children: parseInline(m[1]) }) },
  {
    re: /\[([^\]\n]+)\]\(([^)\s]+)\)/,
    make: (m) => {
      const href = safeHref(m[2])
      return href ? { t: 'link', href, children: parseInline(m[1]) } : { t: 'text', text: m[0] }
    },
  },
  {
    re: /\bhttps?:\/\/[^\s<>()]+[^\s<>().,;:!?'"]/,
    make: (m) => {
      const href = safeHref(m[0])
      return href ? { t: 'link', href, children: [{ t: 'text', text: m[0] }] } : { t: 'text', text: m[0] }
    },
  },
  { re: /(?<![\w@.])@([a-zA-Z0-9][a-zA-Z0-9._-]{1,31})/, make: (m) => ({ t: 'mention', name: m[1].replace(/[._-]+$/, '').toLowerCase() }) },
  { re: /:[a-z0-9_+-]{1,32}:/, make: (m) => ({ t: 'text', text: shortcode(m[0]) }) },
]

export function parseInline(text: string): Inline[] {
  const out: Inline[] = []
  let rest = text
  while (rest) {
    let best: { index: number; m: RegExpExecArray; make: (m: RegExpExecArray) => Inline } | null = null
    for (const rule of inlineRules) {
      const m = rule.re.exec(rest)
      if (m && (!best || m.index < best.index)) best = { index: m.index, m, make: rule.make }
    }
    if (!best) {
      out.push({ t: 'text', text: rest })
      break
    }
    if (best.index > 0) out.push({ t: 'text', text: rest.slice(0, best.index) })
    out.push(best.make(best.m))
    rest = rest.slice(best.index + best.m[0].length)
  }
  return out.reduce<Inline[]>((acc, n) => {
    const last = acc[acc.length - 1]
    if (n.t === 'text' && last?.t === 'text') last.text += n.text
    else acc.push(n.t === 'text' ? { ...n } : n)
    return acc
  }, [])
}

export function parseBlocks(text: string): Block[] {
  const lines = text.replace(/\r\n?/g, '\n').split('\n')
  const blocks: Block[] = []
  let para: Inline[][] = []
  const endPara = () => {
    if (para.length) blocks.push({ t: 'p', lines: para })
    para = []
  }
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]
    const fence = /^```\s*([\w+-]*)\s*$/.exec(line)
    if (fence) {
      endPara()
      const body: string[] = []
      for (i++; i < lines.length && !/^```\s*$/.test(lines[i]); i++) body.push(lines[i])
      blocks.push({ t: 'pre', lang: fence[1], text: body.join('\n') })
      continue
    }
    if (/^\s*(-{3,}|\*{3,}|_{3,})\s*$/.test(line)) {
      endPara()
      blocks.push({ t: 'hr' })
      continue
    }
    if (/^>\s?/.test(line)) {
      endPara()
      const quoted: string[] = []
      for (; i < lines.length && /^>\s?/.test(lines[i]); i++) quoted.push(lines[i].replace(/^>\s?/, ''))
      i--
      blocks.push({ t: 'quote', blocks: parseBlocks(quoted.join('\n')) })
      continue
    }
    const list = /^\s*([-*]|\d+[.)])\s+/.exec(line)
    if (list) {
      endPara()
      const ordered = /\d/.test(list[1])
      const items: Inline[][] = []
      for (; i < lines.length; i++) {
        const m = /^\s*([-*]|\d+[.)])\s+(.*)$/.exec(lines[i])
        if (!m || /\d/.test(m[1]) !== ordered) break
        items.push(parseInline(m[2]))
      }
      i--
      blocks.push({ t: ordered ? 'ol' : 'ul', items })
      continue
    }
    if (line.trim() === '') {
      endPara()
      continue
    }
    para.push(parseInline(line))
  }
  endPara()
  return blocks
}
