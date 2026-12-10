import { describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import App from './App.vue'

describe('App', () => {
  it('shows the server version', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ version: '1.2.3' }))))
    const wrapper = mount(App)
    await flushPromises()
    expect(wrapper.text()).toContain('Server 1.2.3')
  })

  it('says when the server cannot be reached', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => { throw new TypeError('offline') }))
    const wrapper = mount(App)
    await flushPromises()
    expect(wrapper.find('[role=alert]').exists()).toBe(true)
  })
})
