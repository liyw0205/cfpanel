import { ref, shallowRef } from 'vue'
import { presentError } from './errors'

type Toast = { id: number; message: string; kind: 'status' | 'alert' }
export const toast = ref<Toast | null>(null)
export const dialogOutlet = shallowRef<HTMLElement | null>(null)
let nextID = 0
let timer: ReturnType<typeof setTimeout> | undefined

export function pauseToast() {
  clearTimeout(timer)
}

export function dismissToast() {
  pauseToast()
  toast.value = null
}

export function resumeToast() {
  pauseToast()
  if (toast.value?.kind === 'status') timer = setTimeout(dismissToast, 5000)
}

export function notify(message: string) {
  toast.value = { id: ++nextID, message, kind: 'status' }
  resumeToast()
}

export function reportError(reason: unknown) {
  pauseToast()
  toast.value = { id: ++nextID, message: presentError(reason), kind: 'alert' }
}
