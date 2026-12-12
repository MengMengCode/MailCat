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

function findByClass(node, className) {
  if (!node) return null
  if (node.type === 1) {
    const cls = node.props.find((prop) => prop.name === 'class')
    const value = cls?.value?.content ?? ''
    if (value.split(/\s+/).includes(className)) return node
  }
  for (const child of node.children || []) {
    const found = findByClass(child, className)
    if (found) return found
  }
  return null
}

function hasVHtml(node) {
  if (!node) return false
  if (node.type === 1 && node.props.some((prop) => prop.name === 'html' || prop.name === 'v-html')) return true
  return (node.children || []).some(hasVHtml)
}

test('plain text body falls back to escaped interpolation when html_body is empty', () => {
  const fallback = findByClass(descriptor.template.ast, 'email-text-fallback')
  assert.ok(fallback, 'EmailDetailDialog must render a text fallback for body-only emails')
  assert.equal(fallback.tag, 'pre', 'fallback must preserve whitespace')

  const interpolation = (fallback.children || []).find((child) => child.type === 5)
  assert.ok(interpolation, 'fallback must use text interpolation')
  assert.match(interpolation.content.content, /email\.body/)

  assert.equal(hasVHtml(descriptor.template.ast), false, 'component must not use v-html')

  const { code, errors: templateErrors } = compileTemplate({
    source: descriptor.template.content,
    filename,
    id: 'email-detail-dialog'
  })
  assert.deepEqual(templateErrors, [])
  assert.match(code, /toDisplayString\([^)]*email\.body\)/, 'body must be escaped via toDisplayString')
  assert.doesNotMatch(code, /innerHTML/)

  // HTML 正常路径仍通过 srcdoc 渲染 sandbox iframe。
  const iframe = findElement(descriptor.template.ast, 'iframe')
  const srcdoc = iframe.props.find((prop) => prop.name === 'srcdoc' || prop.arg?.content === 'srcdoc')
  assert.ok(srcdoc, 'iframe must keep srcdoc binding')
  assert.match(srcdoc.exp?.content ?? srcdoc.value?.content ?? '', /email\.html_body/)
})
