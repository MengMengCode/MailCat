import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

import { parse, compileTemplate } from 'vue/compiler-sfc'

const filename = fileURLToPath(new URL('./EmailDetailDialog.vue', import.meta.url))
const source = readFileSync(filename, 'utf8')
const { descriptor, errors } = parse(source, { filename })

function findElement(node, tag) {
  if (!node) return null
  if (node.type === 1 && node.tag === tag) return node
  for (const child of node.children || []) {
    const found = findElement(child, tag)
    if (found) return found
  }
  return null
}

test('email iframe sandbox is empty and disables scripts and same-origin', () => {
  assert.deepEqual(errors, [], 'SFC must parse without errors')
  assert.ok(descriptor.template, 'component must have a template')

  const iframe = findElement(descriptor.template.ast, 'iframe')
  assert.ok(iframe, 'EmailDetailDialog must render an iframe')

  const sandbox = iframe.props.find((prop) => prop.name === 'sandbox')
  assert.ok(sandbox, 'iframe must declare a sandbox attribute')
  assert.equal(sandbox.value?.content ?? '', '', 'sandbox must be empty')

  const sandboxValues = iframe.props
    .filter((prop) => prop.name === 'sandbox')
    .map((prop) => prop.value?.content ?? '')
    .join(' ')
  assert.doesNotMatch(sandboxValues, /allow-same-origin/)
  assert.doesNotMatch(sandboxValues, /allow-scripts/)

  // srcdoc 与 referrerpolicy 仍需保留。
  assert.ok(iframe.props.some((prop) => prop.name === 'referrerpolicy'))
  assert.ok(iframe.props.some((prop) => prop.name === 'srcdoc' || prop.arg?.content === 'srcdoc'))
})

test('compiled template keeps an empty sandbox', () => {
  const { code, errors: templateErrors } = compileTemplate({
    source: descriptor.template.content,
    filename,
    id: 'email-detail-dialog'
  })
  assert.deepEqual(templateErrors, [])
  assert.match(code, /sandbox:\s*""/)
  assert.doesNotMatch(code, /allow-same-origin/)
  assert.doesNotMatch(code, /allow-scripts/)
})
