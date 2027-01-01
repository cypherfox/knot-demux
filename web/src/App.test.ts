import { mount } from '@vue/test-utils'
import { expect, test } from 'vitest'
import App from './App.vue'

test('the start page says what the app is for', () => {
  const page = mount(App)
  expect(page.get('h1').text()).toBe('knot-demux')
  expect(page.text()).toContain('Send Knot page events to your own receivers')
})
