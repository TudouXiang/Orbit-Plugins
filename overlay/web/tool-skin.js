// Keep browser chrome in the same palette as the embedded tool. The adapter
// reads only injected color tokens and does not depend on the app's DOM.
;(() => {
  const root = document.documentElement
  if (!root.hasAttribute('data-orbit-tool')) return

  function sync() {
    const css = getComputedStyle(root)
    const color = css.getPropertyValue('--orbit-bg').trim()
    if (color && CSS.supports('color', color)) {
      let tags = document.head.querySelectorAll('meta[name="theme-color"]')
      if (!tags.length) {
        const meta = document.createElement('meta')
        meta.name = 'theme-color'
        document.head.append(meta)
        tags = [meta]
      }
      for (const tag of tags) tag.content = color
    }
    // Orbit's light themes can also use pastel accents. Pick button ink
    // from the actual accent instead of assuming a particular theme.
    const hex = css.getPropertyValue('--orbit-accent').trim()
    if (!/^#[\da-f]{6}$/i.test(hex)) return
    const [r, g, b] = hex.slice(1).match(/../g).map((part) => {
      const c = parseInt(part, 16) / 255
      return c <= .04045 ? c / 12.92 : ((c + .055) / 1.055) ** 2.4
    })
    root.dataset.orbitInk = .2126 * r + .7152 * g + .0722 * b > .19 ? 'dark' : 'light'
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', sync, { once: true })
  else sync()
})()
