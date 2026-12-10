<script lang="ts">
import { defineComponent, h, type PropType, type VNode } from 'vue'
import { parseBlocks, type Block, type Inline } from './markdown'

// Renders message text as elements (never as HTML), highlighting mentions of the reader.
export default defineComponent({
  props: {
    text: { type: String, required: true },
    me: { type: String as PropType<string | undefined>, default: undefined },
  },
  setup(props) {
    const inline = (nodes: Inline[]): (VNode | string)[] =>
      nodes.map((n) => {
        switch (n.t) {
          case 'text':
            return n.text
          case 'code':
            return h('code', n.text)
          case 'strong':
            return h('strong', inline(n.children))
          case 'em':
            return h('em', inline(n.children))
          case 'del':
            return h('del', inline(n.children))
          case 'link':
            return h('a', { href: n.href, target: '_blank', rel: 'noopener noreferrer nofollow' }, inline(n.children))
          case 'mention': {
            const self = n.name === props.me || ['channel', 'here', 'everyone'].includes(n.name)
            return h('span', { class: ['mention', { self }] }, `@${n.name}`)
          }
        }
      })
    const block = (b: Block): VNode => {
      switch (b.t) {
        case 'p':
          return h('p', b.lines.flatMap((line, i) => (i ? [h('br'), ...inline(line)] : inline(line))))
        case 'pre':
          return h('pre', h('code', { 'data-lang': b.lang || undefined }, b.text))
        case 'quote':
          return h('blockquote', b.blocks.map(block))
        case 'ul':
        case 'ol':
          return h(b.t, b.items.map((it) => h('li', inline(it))))
        case 'hr':
          return h('hr')
      }
    }
    return () => h('div', { class: 'md' }, parseBlocks(props.text).map(block))
  },
})
</script>
