import type React from 'react'

export function isIMEComposing(e: React.KeyboardEvent | KeyboardEvent): boolean {
  const native = 'nativeEvent' in e ? e.nativeEvent : e
  return Boolean(native.isComposing || (native as KeyboardEvent).keyCode === 229)
}
