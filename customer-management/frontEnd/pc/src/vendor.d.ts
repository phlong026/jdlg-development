// Only the interfaces used by this client, for installed packages without bundled definitions.
declare module 'js-cookie' {
  interface CookieOptions {
    expires?: number | Date
    path?: string
    domain?: string
    secure?: boolean
    sameSite?: 'strict' | 'lax' | 'none'
  }
  const cookies: {
    get(name: string): string | undefined
    set(name: string, value: string | number | boolean, options?: CookieOptions): string | undefined
    remove(name: string, options?: CookieOptions): void
  }
  export default cookies
}

declare module 'path-browserify' {
  const path: Pick<typeof import('node:path').posix, 'resolve' | 'join'>
  export default path
}

declare module 'nprogress' {
  interface Progress {
    configure(options: { showSpinner: boolean }): Progress
    start(): Progress
    done(force?: boolean): Progress
  }
  const progress: Progress
  export default progress
}

declare module 'lodash.merge' {
  export default function merge<T extends object, S extends object>(target: T, source: S): T & S
}

declare module 'sortablejs' {
  export interface SortableEvent {
    oldIndex?: number
    newIndex?: number
    item: HTMLElement
  }
  export interface Options {
    ghostClass?: string
    setData?(transfer: DataTransfer, dragged: HTMLElement): void
    onEnd?(event: SortableEvent): void
  }
  export default class Sortable {
    static create(el: HTMLElement, options?: Options): Sortable
    destroy(): void
  }
}
