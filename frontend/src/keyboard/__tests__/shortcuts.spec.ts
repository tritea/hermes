// 桌面快捷键矩阵（票 P2-04）：键位映射、焦点保护、没有“同意”单键。
import { describe, expect, it } from 'vitest'
import { actionForKey, isEditableTarget, shouldHandleShortcut } from '@/keyboard/shortcuts'

function target(tag: string, contentEditable = false): HTMLElement {
  const element = document.createElement(tag)
  if (contentEditable) element.setAttribute('contenteditable', 'true')
  document.body.appendChild(element)
  return element
}

function event(overrides: Partial<KeyboardEvent> = {}): KeyboardEvent {
  return {
    key: 'd',
    target: document.body,
    defaultPrevented: false,
    ctrlKey: false,
    metaKey: false,
    altKey: false,
    ...overrides,
  } as KeyboardEvent
}

describe('actionForKey', () => {
  it('J/K 上下移动、D 拒绝、H 交回本地、E 聚焦附言', () => {
    expect(actionForKey('j')).toBe('next')
    expect(actionForKey('K')).toBe('previous')
    expect(actionForKey('d')).toBe('deny')
    expect(actionForKey('h')).toBe('handback')
    expect(actionForKey('E')).toBe('focus-deny')
  })

  it('同意没有单键：a / enter / space 都不绑定', () => {
    expect(actionForKey('a')).toBeNull()
    expect(actionForKey('A')).toBeNull()
    expect(actionForKey('Enter')).toBeNull()
    expect(actionForKey(' ')).toBeNull()
  })
})

describe('isEditableTarget', () => {
  it('输入框、文本域、下拉框与 contenteditable 里不响应', () => {
    expect(isEditableTarget(target('input'))).toBe(true)
    expect(isEditableTarget(target('textarea'))).toBe(true)
    expect(isEditableTarget(target('select'))).toBe(true)
    expect(isEditableTarget(target('div', true))).toBe(true)
  })

  it('普通元素与 null 不拦截', () => {
    expect(isEditableTarget(target('div'))).toBe(false)
    expect(isEditableTarget(document.body)).toBe(false)
    expect(isEditableTarget(null)).toBe(false)
  })
})

describe('shouldHandleShortcut', () => {
  it('焦点在输入控件时让路', () => {
    expect(shouldHandleShortcut(event({ target: target('textarea') }))).toBe(false)
    expect(shouldHandleShortcut(event({ target: target('input') }))).toBe(false)
  })

  it('带修饰键或已被处理时不响应', () => {
    expect(shouldHandleShortcut(event({ ctrlKey: true }))).toBe(false)
    expect(shouldHandleShortcut(event({ metaKey: true }))).toBe(false)
    expect(shouldHandleShortcut(event({ altKey: true }))).toBe(false)
    expect(shouldHandleShortcut(event({ defaultPrevented: true }))).toBe(false)
  })

  it('普通焦点下的 D 响应；同意键不响应', () => {
    expect(shouldHandleShortcut(event({ key: 'd' }))).toBe(true)
    expect(shouldHandleShortcut(event({ key: 'a' }))).toBe(false)
  })
})