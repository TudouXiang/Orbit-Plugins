// This panel is loaded only when #mihomo opens. All controller I/O goes
// through the currently selected Orbit host, including the Verge named pipe.
const mihomoDesk = (() => {
  const esc = escapeText
  const panes = {
    groups: '代理节点',
    connections: '活跃连接',
    rules: '分流规则',
    providers: '订阅',
    config: '运行参数',
  }
  const modes = { rule: '规则', global: '全局', direct: '直连' }
  const types = {
    Selector: '手动选择',
    Fallback: '故障转移',
    URLTest: '自动选择',
    LoadBalance: '负载均衡',
    Relay: '链式代理',
    Direct: '直连',
    Reject: '拦截',
  }
  const labelType = (t) => (Object.hasOwn(types, t) ? types[t] : t)
  const bytes = (n) => {
    if (!Number.isFinite(n)) return '—'
    const power = Math.max(0, Math.min(4, Math.floor(Math.log2(n || 1) / 10)))
    const value = n / 1024 ** power
    return (
      value.toFixed(!power || value >= 100 ? 0 : value >= 10 ? 1 : 2) +
      ' ' +
      ['B', 'KiB', 'MiB', 'GiB', 'TiB'][power]
    )
  }
  const date = (v) => {
    const d = new Date(v)
    return d.getFullYear() > 2000
      ? d.toLocaleString('zh-CN', {
          month: 'short',
          day: 'numeric',
          hour: '2-digit',
          minute: '2-digit',
          hour12: false,
        })
      : '—'
  }
  const button = (cmd, text, mark = '', cls = '') =>
    `<button type="button" data-mh="${cmd}" class="lab-button ${cls}">${mark ? icon(mark, 15) : ''}${esc(text)}</button>`
  const option = (v, t, selected) =>
    `<option value="${esc(v)}" ${v === selected ? 'selected' : ''}>${esc(t)}</option>`
  const hint = (text) => `<p class="mh-empty">${esc(text)}</p>`
  const mark = `<svg class="mh-mark" viewBox="0 0 76 60" fill="none" aria-hidden="true">
 <defs><linearGradient id="mh-fur" x2="1" y2="1"><stop stop-color="var(--violet)"/><stop offset="1" stop-color="var(--mh-ocean)"/></linearGradient></defs>
 <ellipse cx="37" cy="31" rx="36" ry="12" transform="rotate(-25 37 31)" stroke="var(--violet)" stroke-width="1.4" opacity=".5"/>
 <path d="M13 28 14 8Q15 2 20 7L30 15Q37 13 45 15L56 7Q61 2 61 9L62 28Q68 52 38 54Q8 53 13 28Z" fill="url(#mh-fur)" stroke="var(--panel)" stroke-width="2.5"/>
 <path d="m18 12 7 6-7 4zm38 0-7 6 7 4Z" fill="var(--panel)" opacity=".6"/>
 <path d="M23 29q6-5 14-4 12-1 16 4 6 13-15 15-20-1-15-15Z" fill="var(--bg)"/>
 <path d="M30 32v4m15-4v4" stroke="var(--fg)" stroke-width="3.2" stroke-linecap="round"/>
 <path d="m38 30-3 5h3l-1 4 4-6h-3Z" fill="var(--violet)"/>
 <path d="M4 43q-3 15 30 3 35-14 36-30" stroke="var(--fg)" stroke-width="1.4" opacity=".8"/><circle cx="61" cy="28" r="3.1" fill="var(--fg)"/></svg>`
  let root,
    session,
    source,
    tab,
    meta,
    config,
    groups,
    rules,
    providers,
    live,
    points,
    timer,
    paused,
    polling,
    writing,
    groupName,
    target,
    sort,
    filter,
    maxRows,
    draft,
    delayRun,
    queries,
    failed,
    sequence,
    measurements,
    revert,
    connectionOrder,
    lastConfig,
    groupsAt
  const $m = (q) => root?.querySelector(q)
  const request = (key, data, fresh = false, signal = session.signal) =>
    api(
      'mihomo/' + key + '?source=' + encodeURIComponent(source) + (fresh ? '&fresh=1' : ''),
      data,
      signal,
    )
  const change = (q, value) => {
    const t = $m(q)
    if (t && t.textContent !== String(value)) t.textContent = value
  }
  const saving = () => !!state?.lowBandwidth
  const windowKey = () => new URLSearchParams({
    source, query: (queries.connections || '').trim(), order: connectionOrder, limit: maxRows,
  }).toString()
  function cancelPoll() {
    clearTimeout(timer)
    polling?.abort()
    polling = null
  }
  function bandwidthChanged() {
    cancelPoll()
    if (!paused && !document.hidden) poll()
  }
  function hide() {
    cancelPoll()
    session?.abort()
    delayRun?.abort()
    if (root) {
      root.onclick = root.oninput = root.onchange = null
    }
    root = session = source = groups = config = live = providers = rules = delayRun = null
  }
  function show(el) {
    hide()
    root = el
    session = new AbortController()
    root.onclick = onClick
    root.oninput = onInput
    root.onchange = onChange
    root.classList.add('mh-console')
    tab = 'groups'
    points = []
    draft = {}
    measurements = new Map()
    queries = {}
    maxRows = 50
    sort = 'original'
    revert = null
    connectionOrder = 'start'
    filter = ''
    groupName = ''
    target = 'github'
    paused = writing = false
    polling = null
    failed = sequence = lastConfig = groupsAt = 0
    document.addEventListener(
      'visibilitychange',
      () => {
        bandwidthChanged()
      },
      { signal: session.signal },
    )
    return init()
  }
  function empty(title, detail, actions) {
    root.innerHTML = `<section class="mh-welcome">${mark}<div><h2>${esc(title)}</h2><p>${esc(detail)}</p><div class="mh-tools">${actions}</div></div></section>`
  }
  async function init() {
    const active = session
    if (state.preview) return empty('Mihomo 控制台', '请通过本人管理入口查看线路和连接。', '')
    if (!state.remoteOwner && !state.pairedByLogin && !sessionStorage.orbitOperator)
      return empty(
        'Mihomo 控制台',
        '查看代理流量、选择节点，在这里调整本机核心的运行参数。',
        button('unlock', '验证本机权限', 'lock', 'primary'),
      )
    root.innerHTML = hint('读取本机控制器…')
    try {
      const info = await api('mihomo', null, active.signal)
      if (active !== session) return
      meta = info
      source = meta.source
      if (!meta.port)
        return empty(
          '连接 Mihomo',
          meta.verge
            ? '已发现本机 Clash Verge，可以直接连接，无需填写控制端口或密钥。'
            : '请先在本机 Mihomo 启用 external-controller，例如 127.0.0.1:9090，再填写控制端口和密钥。不要填代理端口。',
          (meta.verge ? button('pipe', '连接 Clash Verge', 'clashCore', 'primary') : '') +
            button('setup', '设置控制端口', 'settings', meta.verge ? '' : 'primary'),
        )
      root.innerHTML = `<div class="mh-lead">
    <div class="mh-brand">${mark}<div><h2><span id="mh-dot"></span><span id="mh-title">正在连接</span></h2>
     <button type="button" data-mh="setup">${meta.port === -1 ? 'Clash Verge · 本机管道' : '127.0.0.1 · ' + meta.port}${icon('settings', 14)}</button></div></div>
     <div class="mh-tools"><a class="lab-button" href="#smartclash">智能分流</a><div class="mh-modes" role="group" aria-label="代理模式">${Object.entries(
       modes,
     )
       .map(
         ([key, value]) =>
           `<button type="button" data-mh="mode" data-value="${key}" disabled>${value}</button>`,
       )
       .join('')}</div>
     <button class="mh-icon" type="button" data-mh="refresh" title="重新读取" aria-label="重新读取">${icon('refresh', 17)}</button></div></div>
    <div class="mh-flash" role="alert" hidden></div>
    <div class="mh-strip">
      <div class="mh-reading mh-down"><small>↓ 下载速度</small><strong id="mh-down">—</strong><span id="mh-d-total"></span></div>
      <div class="mh-reading mh-up"><small>↑ 上传速度</small><strong id="mh-up">—</strong><span id="mh-u-total"></span></div>
      <div class="mh-plot"><svg viewBox="0 0 480 82" preserveAspectRatio="none" role="img" aria-label="最近一分钟上传和下载速度">
       ${['down', 'up'].map((k) => `<defs><linearGradient id="mh-${k}-fill" x2="0" y2="1"><stop stop-color="var(--mh-${k})" stop-opacity=".26"/><stop offset="1" stop-color="var(--mh-${k})" stop-opacity=".01"/></linearGradient></defs>`).join('')}
       <path d="M0 15H480 M0 43H480 M0 70H480" stroke="var(--line)" stroke-dasharray="3 5"/>
       ${['down', 'up'].map((k) => `<path class="mh-area-${k}" fill="url(#mh-${k}-fill)"/><path class="mh-path-${k}" fill="none" stroke="var(--mh-${k})" stroke-linecap="round" stroke-linejoin="round" stroke-width="1.9" vector-effect="non-scaling-stroke"/><circle class="mh-point-${k}" r="2.7" fill="var(--mh-${k})" cx="476" cy="-10"/>`).join('')}</svg>
       <span class="mh-caption">正在采样</span></div>
      <div class="mh-stats"><button data-mh="connections" type="button">${icon('link', 16)}活跃连接<b id="mh-count">—</b></button><div>${icon('memory', 16)}核心内存<b id="mh-memory">—</b></div></div>
    </div>
    <div class="mh-nav"><div role="group" aria-label="Mihomo 功能">${Object.entries(panes)
      .map(([key, value]) => `<button type="button" data-mh="tab" data-value="${key}">${value}</button>`)
      .join('')}</div>
     <button type="button" data-mh="pause" id="mh-pause" aria-label="暂停或继续刷新" title="暂停或继续刷新">实时更新</button></div>
    <section id="mh-view"></section>`
      readVersion()
      poll()
      const startup = readConfig()
      await Promise.all([startup, openPane(false, startup)])
    } catch (e) {
      if (active !== session) return
      if (e.message.includes('停用'))
        return empty(
          'Mihomo 已停用',
          '启用插件即可恢复使用原有连接。',
          '<a class="lab-button" href="#plugins">前往插件管理</a>',
        )
      empty(
        '控制台暂不可用',
        e.message,
        button('unlock', '重新验证', 'lock') + button('reload', '重新加载', 'refresh'),
      )
    }
  }
  const note = (msg = '') => {
    const line = $m('.mh-flash')
    if (line) {
      line.hidden = !msg
      line.textContent = msg
    }
  }
  async function readVersion() {
    const active = session
    try {
      const v = await request('version')
      if (active === session) change('#mh-title', 'Mihomo ' + v.version)
    } catch {
      if (active === session) change('#mh-title', 'Mihomo')
    }
  }
  function draw(data) {
    const before = live
    live = data
    change('#mh-count', data.count)
    change('#mh-memory', data.memory ? bytes(data.memory) : '—')
    change('#mh-d-total', '累计 ' + bytes(data.downloadTotal))
    change('#mh-u-total', '累计 ' + bytes(data.uploadTotal))
    const dt = (data.at - before?.at) / 1000
    if (
      dt > 0.4 &&
      dt < (saving() ? 25 : 12) &&
      data.downloadTotal >= before.downloadTotal &&
      data.uploadTotal >= before.uploadTotal
    ) {
      const down = (data.downloadTotal - before.downloadTotal) / dt,
        up = (data.uploadTotal - before.uploadTotal) / dt
      change('#mh-down', bytes(down) + '/s')
      change('#mh-up', bytes(up) + '/s')
      points.push({ at: data.at, up, down })
      while (points.length && points[0].at < data.at - 60000) points.shift()
      const peak = Math.max(1024, ...points.flatMap((v) => [v.down, v.up]))
      const span = Math.max(1, data.at - points[0].at)
      const x = (v) => (476 - ((data.at - v.at) * 472) / span).toFixed(1)
      change('.mh-caption', points.length < 2 ? '正在采样' : '最近 ' + Math.round(span / 1000) + ' 秒')
      for (const k of ['down', 'up']) {
        const y = (v) => (73 - (65 * v[k]) / peak).toFixed(1)
        const start = x(points[0])
        const path = 'M' + points.map((v) => x(v) + ' ' + y(v)).join(' L')
        $m('.mh-path-' + k).setAttribute('d', path)
        $m('.mh-area-' + k).setAttribute('d', path + ' L476 77 L' + start + ' 77 Z')
        $m('.mh-point-' + k).setAttribute('cy', y(points.at(-1)))
      }
    } else if (
      !before ||
      dt >= (saving() ? 25 : 12) ||
      data.downloadTotal < before.downloadTotal ||
      data.uploadTotal < before.uploadTotal
    ) {
      points = []
      change('.mh-caption', '正在采样')
      for (const k of ['down', 'up']) {
        change('#mh-' + k, '—')
        $m('.mh-path-' + k).removeAttribute('d')
        $m('.mh-area-' + k).removeAttribute('d')
        $m('.mh-point-' + k).setAttribute('cy', '-10')
      }
    }
  }
  async function poll() {
    if (!root || !$m('#mh-view') || polling || document.hidden || paused) return
    const detail = tab === 'connections'
    const controller = new AbortController()
    polling = controller
    clearTimeout(timer)
    try {
      const data = detail && saving()
        ? await api('mihomo/connections?' + windowKey(), null, controller.signal)
        : await request(detail ? 'connections' : 'totals', null, false, controller.signal)
      if (polling !== controller) return
      draw(data)
      if (detail && tab === 'connections') paintConnections()
      failed = 0
      $m('#mh-dot').dataset.online = 'yes'
      change('#mh-pause', paused ? '已暂停' : '实时更新')
      if (!writing && !dirty() && Date.now() - lastConfig > (saving() ? 60000 : 20000)) readConfig()
    } catch (e) {
      if (polling !== controller) return
      failed++
      $m('#mh-dot').dataset.online = 'no'
      change('#mh-pause', '重试中')
      if (failed === 1) toast(e.message, true)
      if (failed >= 2) {
        change('#mh-down', '—')
        change('#mh-up', '—')
        change('.mh-caption', '连接中断 · 正在重试')
      }
    } finally {
      if (polling === controller) {
        polling = null
        if (!paused && !document.hidden)
          timer = setTimeout(
            poll,
            Math.min((saving() ? 10000 : 2000) * 2 ** failed, saving() ? 60000 : 30000),
          )
      }
    }
  }
  async function readConfig(fresh = false) {
    const active = session,
      previous = config
    lastConfig = Date.now()
    try {
      const data = await request('config', null, fresh)
      if (active !== session || config !== previous || dirty() || writing) return
      if (revert && data.revision !== revert.revision) revert = null
      config = data
      modesState()
      if (tab === 'config' && previous?.revision !== data.revision) paintConfig()
    } catch (e) {
      if (active === session) note(e.message)
    }
  }
  function modesState() {
    const current = config?.values.mode
    for (const b of root.querySelectorAll('[data-mh=mode]')) {
      b.setAttribute('aria-pressed', b.dataset.value === current)
      b.disabled = !!(meta.readOnly || writing || dirty() || !config?.editable?.includes('mode'))
      b.title = dirty()
        ? '请先保存或放弃参数更改'
        : { rule: '按配置规则分流', direct: '所有流量直接连接', global: '所有流量使用 GLOBAL 组' }[
            b.dataset.value
          ]
    }
  }
  async function refresh() {
    if (!root || writing) return
    if (!source || !$m('#mh-view')) return show(root)
    if (dirty()) return toast('有未保存的参数，请先保存或放弃')
    if (delayRun) return toast('请先完成或停止测速')
    const active = session
    try {
      const info = await api('mihomo', null, active.signal)
      if (active !== session) return
      if (info.source !== source) return show(root)
    } catch (e) {
      if (active === session) note(e.message)
      return
    }
    note()
    measurements.clear()
    readVersion()
    readConfig(true)
    poll()
    return openPane(true)
  }
  function goTab(next) {
    if (next === tab) return
    if (delayRun) delayRun.abort()
    const changingList = next === 'connections' || tab === 'connections'
    tab = next
    filter = ''
    maxRows = 50
    if (changingList) bandwidthChanged()
    openPane()
  }
  const view = () => $m('#mh-view')
  async function openPane(fresh = false, initialConfig) {
    const active = session,
      id = ++sequence
    for (const b of root.querySelectorAll('[data-mh=tab]'))
      b.setAttribute('aria-pressed', tab === b.dataset.value)
    if (tab === 'config') {
      if (!config) readConfig(true)
      return paintConfig()
    }
    const placeholder = hint('正在读取' + panes[tab] + '…')
    if (tab === 'connections') {
      view().innerHTML = `<div class="mh-tools mh-bar">${search('搜索域名、进程或线路')}<select id="mh-connection-order" aria-label="连接排序">${[
        ['start', '最近连接'],
        ['download', '下载最多'],
        ['upload', '上传最多'],
      ]
        .map(([key, title]) => option(key, title, connectionOrder))
        .join(
          '',
        )}</select><span class="mh-grow"></span><span id="mh-connection-note"></span></div><div id="mh-connections">${placeholder}</div>`
      if (live?.connections) paintConnections()
      else if (paused)
        view().querySelector('#mh-connections').innerHTML = hint('已暂停刷新，继续更新以读取连接。')
      return
    }
    if (tab === 'groups' && groups && !fresh && Date.now() - groupsAt < 5000) return paintGroups()
    view().innerHTML = placeholder
    try {
      const data = await request(tab, null, fresh)
      // Fetch in parallel, but pick the initial group only after we know the mode.
      if (initialConfig) await initialConfig
      if (active !== session || sequence !== id) return
      if (tab === 'groups') {
        groups = data
        groupsAt = Date.now()
        paintGroups()
      }
      if (tab === 'providers') {
        providers = data
        paintProviders()
      }
      if (tab === 'rules') {
        rules = data
        paintRules()
      }
    } catch (e) {
      if (active === session && sequence === id)
        view().innerHTML =
          hint(e.message) +
          button('refresh', '重试', 'refresh') +
          button('setup', '控制器设置', 'settings')
    }
  }
  function search(title) {
    return `<label class="lab-search">${icon('search', 16)}<input id="mh-search" type="search" aria-label="${esc(title)}" placeholder="${esc(title)}" value="${esc(queries[tab] || '')}"></label>`
  }
  const matches = (...terms) =>
    !queries[tab]?.trim() || terms.join(' ').toLowerCase().includes(queries[tab].trim().toLowerCase())
  const more = (count) =>
    count > maxRows
      ? button(
          'more',
          '再显示 ' + Math.min(count - maxRows, 50) + ' 条 · 剩余 ' + (count - maxRows),
          'chevron',
          'mh-more',
        )
      : ''

  const currentGroup = () => groups?.groups?.find((g) => g.name === groupName)
  const realNode = (name) => (Object.hasOwn(groups.nodes, name) ? groups.nodes[name] : {})
  const measurement = (name) => measurements.get(target)?.get(name)
  const ms = (name) => measurement(name)?.ms ?? realNode(name).delay
  const color = (delay) =>
    delay > 0 ? (delay <= 150 ? 'fast' : delay <= 350 ? 'fair' : 'slow') : 'none'
  function wave(values) {
    if (!values?.length) return ''
    const max = Math.max(1, ...values)
    return `<svg class="mh-spark" viewBox="0 0 72 22" aria-hidden="true">${values
      .slice(-10)
      .map(
        (v, i) =>
          `<rect width="4" rx="2" x="${i * 7}" y="${21 - Math.max(3, (18 * v) / max)}" height="${Math.max(3, (18 * v) / max)}" fill="currentColor" opacity="${0.42 + 0.05 * i}"/>`,
      )
      .join('')}</svg>`
  }
  function paintGroups() {
    if (!groups?.groups?.length) {
      view().innerHTML = hint('核心中没有可见的策略组，请检查当前配置。')
      return
    }
    if (!currentGroup()) {
      groupName = (
        (config?.values.mode === 'global' && groups.groups.find((g) => g.name === 'GLOBAL')) ||
        groups.groups.find((g) => g.selectable && g.name !== 'GLOBAL') ||
        groups.groups[0]
      ).name
    }
    const priorScroll = $m('.mh-rail')
    const top = priorScroll?.scrollTop,
      left = priorScroll?.scrollLeft
    const g = currentGroup()
    const blocked = groups.autoGroup === g.name
    view().innerHTML = `<div class="mh-routing">
    <aside><div class="mh-small">策略组 <span>${groups.groups.length}</span></div><div class="mh-rail">${groups.groups.map((v, i) => `<button type="button" data-mh="group" data-index="${i}" aria-pressed="${v === g}" title="${esc(v.name + ' · ' + v.current)}"><span>${esc(v.name)}</span><small>${esc(v.current || labelType(v.type))}</small><b>${v.nodes.length}</b></button>`).join('')}</div></aside>
    <div class="mh-members">
    <div class="mh-tools mh-bar">${search('搜索节点或协议')}
    <select aria-label="节点排序" id="mh-sort">${[
      ['original', '默认排序'],
      ['delay', '延迟优先'],
      ['name', '按名称'],
    ]
      .map(([v, t]) => option(v, t, sort))
      .join('')}</select>
    <span class="mh-grow"></span>
    <div class="mh-check"><select aria-label="测速目标" id="mh-target" ${delayRun ? 'disabled' : ''}>${groups.targets.map((t) => option(t.id, t.name, target)).join('')}</select>${button('test', delayRun ? '停止测速' : '测速', 'bolt', 'mh-tint')}</div>
    </div>
    <div class="mh-toolnote"><span>${esc(labelType(g.type))} · ${esc(g.current || '尚无当前节点')}</span><span id="mh-progress"></span></div>
    ${blocked ? '<p class="mh-explain">此组由 Orbit 自动切换。<a href="#network">前往网络质量管理</a></p>' : ''}
    ${groups.warning ? hint(groups.warning) : ''}
    <div id="mh-rows"></div></div></div>`
    if (priorScroll) {
      $m('.mh-rail').scrollTop = top
      $m('.mh-rail').scrollLeft = left
    }
    paintNodes()
  }
  function candidates() {
    const g = currentGroup()
    const rows = g.nodes.filter((name) => matches(name, realNode(name).type))
    if (sort === 'delay') rows.sort((a, b) => (ms(a) || Infinity) - (ms(b) || Infinity))
    if (sort === 'name') rows.sort((a, b) => a.localeCompare(b, 'zh-CN'))
    return rows
  }
  function paintNodes() {
    if (tab !== 'groups' || !$m('#mh-rows')) return
    const g = currentGroup(),
      rows = candidates()
    const enabled =
      g.selectable && g.name !== groups.autoGroup && !meta.readOnly && !writing && !delayRun
    const test = $m('[data-mh=test]')
    const names = rows.filter((k) => realNode(k).testable)
    test.disabled = !!(meta.readOnly || writing || (!names.length && !delayRun))
    test.title = delayRun ? '停止剩余检测' : '测试筛选范围内的 ' + names.length + ' 个节点'
    if (!delayRun) change('#mh-progress', rows.length + ' 个节点')
    $m('#mh-rows').innerHTML =
      rows
        .slice(0, maxRows)
        .map((name) => {
          const v = realNode(name),
            delay = ms(name),
            current = name === g.current
          const r = measurement(name)
          const info = delay ? delay + ' ms' : r || v.alive === false ? '超时' : '—'
          return `<div class="mh-node" data-current="${current}" data-speed="${color(delay)}">
      <button type="button" class="mh-pick" data-mh="select" data-name="${esc(name)}" ${enabled && !current ? '' : 'disabled'} aria-pressed="${current}" title="${esc((current ? '当前节点 · ' : enabled ? '切换到 · ' : '') + name)}"><i>${current ? icon('check', 12) : ''}</i>
      <span class="mh-filename">${esc(name)}</span>${current ? '<small>当前</small>' : ''}</button>
      <span class="mh-kind">${esc(labelType(v.type))}${v.udp ? ' · UDP' : ''}</span>
      <span class="mh-latency">${wave(v.history)}<b title="${esc(r ? r.detail || '本次测速' : '核心最近记录')}">${info}</b></span>
      ${v.testable ? `<button type="button" data-mh="one" class="mh-icon" data-name="${esc(name)}" aria-label="测速 ${esc(name)}" title="单独测速" ${meta.readOnly || delayRun || writing ? 'disabled' : ''}>${icon('bolt', 15)}</button>` : '<span></span>'}
     </div>`
        })
        .join('') + more(rows.length) || hint('没有匹配的节点。')
  }
  function confirm(title, description, label, fn, danger = false) {
    const active = session
    popup(
      title,
      description,
      label,
      async () => {
        const form = modal.querySelector('form'),
          b = form.querySelector('[type=submit]')
        if (b.disabled || writing || active !== session) return
        b.disabled = writing = true
        try {
          const message = await fn()
          if (active !== session) return
          if (form.isConnected) modal.close()
          if (message) toast(message)
        } catch (e) {
          if (form.isConnected) form.querySelector('.form-error').textContent = e.message
          else if (active === session) note(e.message)
        } finally {
          b.disabled = false
          if (active === session) {
            writing = false
            modesState()
            paintNodes()
          }
        }
      },
      danger,
    )
  }
  function select(name) {
    const g = currentGroup()
    if (!g || !g.selectable || delayRun || name === g.current) return
    confirm(
      '切换代理节点',
      `<div class="mh-diff"><b>${esc(g.name)}</b><span>${esc(g.current)} → ${esc(name)}</span></div><p>新连接将使用选中的线路，已有连接不会被强制断开。</p>`,
      '确认切换',
      async () => {
        const data = await request('select', {
          group: g.name,
          current: g.current,
          node: name,
          confirm: true,
        })
        groups = data
        groupsAt = Date.now()
        if (tab === 'groups') paintGroups()
        return '已切换到 ' + name
      },
    )
  }
  async function testDelay(name) {
    if (delayRun) {
      delayRun.abort()
      return
    }
    const g = currentGroup()
    const list = name ? [name] : candidates().filter((n) => realNode(n).testable)
    if (!g || !list.length || writing) return
    const run = (delayRun = new AbortController())
    const picked = target
    if (!measurements.has(picked)) measurements.set(picked, new Map())
    const results = measurements.get(picked)
    let done = 0,
      ok = 0
    note()
    paintGroups()
    try {
      while (done < list.length) {
        change('#mh-progress', '测速中 ' + done + ' / ' + list.length)
        const nodes = list.slice(done, done + 12)
        const rows = await request('delay', { target: picked, group: g.name, nodes }, false, run.signal)
        if (run !== delayRun) return
        for (const row of rows) {
          results.set(row.node, row)
          if (row.ok) ok++
        }
        done += nodes.length
        paintNodes()
      }
      toast('测速完成，' + ok + ' / ' + list.length + ' 个节点可用')
    } catch (e) {
      if (run === delayRun && !run.signal.aborted) note(e.message)
    } finally {
      if (run === delayRun) {
        delayRun = null
        if (tab === 'groups') paintGroups()
      }
    }
  }
  function paintConnections() {
    const box = $m('#mh-connections')
    if (!box || tab !== 'connections') return
    const paged = Number.isInteger(live?.matched)
    const all = live?.connections || [],
      rows = paged ? all : all.filter((v) =>
        matches(v.host, v.process, v.network, v.port, v.rule, ...(v.chains || [])),
      )
    if (!paged && connectionOrder !== 'start') rows.sort((a, b) => b[connectionOrder] - a[connectionOrder])
    change(
      '#mh-connection-note',
      (live?.count > (live.retained ?? all.length) ? '最近 ' + (live.retained ?? all.length) + ' 条 · ' : '') +
        (paged ? live.matched : rows.length) + ' 条连接',
    )
    const html =
      rows
        .slice(0, maxRows)
        .map(
          (v) => `<div class="mh-session">
    <div><b>${esc(v.host || '未知目标')}${v.port ? ':' + v.port : ''}</b><small>${esc([v.process, v.network?.toUpperCase(), date(v.start)].filter(Boolean).join(' · '))}</small></div>
    <div><span>${esc((v.chains || []).join(' ← ') || '—')}</span><small>${esc(v.rule || '—')}</small></div>
    <div class="mh-transfer"><span>↓ ${bytes(v.download)}</span><small>↑ ${bytes(v.upload)}</small></div>
    <button class="mh-icon" type="button" data-mh="close" data-id="${esc(v.id)}" aria-label="断开 ${esc(v.host)}" title="断开此连接" ${meta.readOnly ? 'disabled' : ''}>${icon('close', 16)}</button></div>`,
        )
        .join('') + more(paged ? live.matched : rows.length) || hint(live?.count ? '没有匹配的连接。' : '暂无活跃连接。')
    if (box.previous !== html) {
      const focus = box.contains(document.activeElement) ? document.activeElement.dataset.id : null
      box.innerHTML = html
      box.previous = html
      if (focus)
        box.querySelector('[data-id="' + CSS.escape(focus) + '"]')?.focus({ preventScroll: true })
    }
  }
  function closeOne(id) {
    const item = live?.connections?.find((v) => v.id === id)
    if (!item) return toast('连接已结束')
    confirm(
      '断开这条连接？',
      `<p>${esc(item.process)} · ${esc(item.host)}:${item.port}</p><p>这可能中断正在传输的数据，应用也可能自动重连。</p>`,
      '断开连接',
      async () => {
        await request('close', { id, confirm: true })
        if (live?.connections) live.connections = live.connections.filter((v) => v.id !== id)
        paintConnections()
        bandwidthChanged()
        return '已请求断开连接'
      },
      true,
    )
  }
  function paintRules() {
    const list = rules.rules || []
    view().innerHTML = `<div class="mh-tools mh-bar">${search('搜索规则、域名或策略')}
  <select id="mh-filter" aria-label="规则类型"><option value="">全部类型</option>${[...new Set(list.map((v) => v.type))].map((v) => option(v, v, filter)).join('')}</select><span class="mh-grow"></span><small id="mh-rule-note"></small></div><div id="mh-rules"></div>`
    paintRuleRows()
  }
  function paintRuleRows() {
    const list = rules.rules || []
    const rows = list.filter(
      (v) => (!filter || v.type === filter) && matches(v.payload, v.type, v.proxy),
    )
    change(
      '#mh-rule-note',
      rows.length +
        ' 条匹配 · ' +
        (rules.total > list.length ? '仅加载前 ' + list.length + ' 条' : '按优先级排列'),
    )
    $m('#mh-rules').innerHTML =
      rows
        .slice(0, maxRows)
        .map(
          (v) =>
            `<div class="mh-rule"><small>${v.index}</small><span>${esc(v.type)}</span><b>${esc(v.payload || '全部请求')}</b><span>${esc(v.proxy)}</span><small>${v.disabled ? '已停用' : v.hits ? '命中 ' + v.hits : ''}</small></div>`,
        )
        .join('') + more(rows.length) || hint('没有匹配的规则。')
  }
  function paintProviders() {
    const list = providers.items || []
    const section = (kind, title) => {
      const rows = list.map((v, i) => [v, i]).filter(([v]) => v.kind === kind)
      if (!rows.length) return ''
      return (
        `<h3 class="mh-section">${title} <small>${rows.length}</small></h3>` +
        rows
          .map(
            ([
              v,
              i,
            ]) => `<div class="mh-provider"><div><b>${esc(v.name)}</b><small>${esc(v.vehicle)} · ${v.count} ${kind === 'rules' ? '条规则' : '个节点'}</small></div><small>${date(v.updated)} 更新</small>
   <button type="button" class="lab-button" data-mh="provider" data-index="${i}" ${v.refreshable && !meta.readOnly ? '' : 'disabled'}>${v.refreshable ? icon('refresh', 15) + '更新' : '本地'}</button></div>`,
          )
          .join('')
      )
    }
    view().innerHTML =
      (providers.partial ? hint('部分订阅未能读取，可稍后刷新。') : '') +
      (section('proxies', '节点订阅') + section('rules', '规则订阅') ||
        hint('当前配置没有独立的订阅提供器。'))
  }
  function updateProvider(i) {
    const v = providers.items[i]
    confirm(
      '更新订阅',
      `<p>由 Mihomo 重新获取「${esc(v.name)}」。更新后可用线路或分流规则可能发生变化。</p>`,
      '立即更新',
      async () => {
        await request('providers', { name: v.name, kind: v.kind, confirm: true })
        groups = rules = null
        await openPane(true)
        return '订阅已更新'
      },
    )
  }

  const fields = [
    [
      '代理与解析',
      [
        ['mode', '代理模式', '规则按域名和 IP 分流，全局使用 GLOBAL，直连绕过代理。', modes],
        [
          'log-level',
          '日志级别',
          '临时排查问题可使用调试级别。',
          { silent: '静默', error: '错误', warning: '警告', info: '信息', debug: '调试' },
        ],
        [
          'find-process-mode',
          '进程匹配',
          '按需查找可减少系统开销。',
          { strict: '按需', always: '总是', off: '关闭' },
        ],
        ['ipv6', 'IPv6', '允许核心解析和使用 IPv6 地址。'],
        ['tcp-concurrent', 'TCP 并发连接', '同时尝试多个可用地址，以最先连接的为准。'],
        ['sniffing', '域名嗅探', '尝试从连接信息识别真实域名。'],
        ['allow-lan', '允许局域网访问', '允许其他设备访问代理监听端口，请先核对访问范围。'],
        ['unified-delay', '统一延迟', '统一不同代理协议的延迟计算。'],
      ],
    ],
    [
      '监听端口',
      [
        ['mixed-port', '混合端口', '同一端口提供 HTTP 和 SOCKS 代理，0 表示关闭。'],
        ['port', 'HTTP 端口', '独立 HTTP 代理，0 表示关闭。'],
        ['socks-port', 'SOCKS 端口', '独立 SOCKS 代理，0 表示关闭。'],
        ['redir-port', 'Redir 端口', '透明代理，需系统支持。'],
        ['tproxy-port', 'TProxy 端口', '透明代理，需系统支持。'],
      ],
    ],
    [
      'TUN 虚拟网卡',
      [
        ['tun.enable', '启用 TUN', '以虚拟网卡接管系统流量，需要相应系统权限。'],
        [
          'tun.stack',
          '网络栈',
          '选择虚拟网卡的协议栈。',
          { system: 'System', gvisor: 'gVisor', mixed: 'Mixed', mips: 'Mips' },
        ],
        ['tun.auto-route', '自动路由', '让核心自动设置系统路由。'],
        ['tun.auto-detect-interface', '自动检测出口', '根据当前网络选择出口网卡。'],
        ['tun.strict-route', '严格路由', '限制绕过虚拟网卡的流量。'],
        ['tun.mtu', 'MTU', '最大传输单元，0 表示默认，或填写 1280 至 65535。'],
      ],
    ],
    [
      '连接保活',
      [
        ['disable-keep-alive', '禁用保活', '关闭 TCP 保活探测。'],
        ['keep-alive-interval', '探测间隔', '单位为秒。'],
        ['keep-alive-idle', '空闲时间', '首次保活探测前的空闲秒数。'],
      ],
    ],
  ]
  const fieldMap = new Map(fields.flatMap(([, rows]) => rows.map((v) => [v[0], v])))
  const dirty = () => Object.keys(draft).length
  const display = (key, v) =>
    typeof v === 'boolean' ? (v ? '开启' : '关闭') : (fieldMap.get(key)?.[3]?.[v] ?? v)
  function paintConfig() {
    if (!config) {
      view().innerHTML = hint('正在读取运行参数…') + button('refresh', '重试', 'refresh')
      return
    }
    view().innerHTML = `<div class="mh-help">${icon('settings', 16)}<span>只修改当前核心。重新加载配置或切换订阅后，参数可能恢复。</span>
    <div class="mh-tools">${revert ? button('undo', '撤销上次修改', 'history') : ''}${button('setup', '控制器设置', 'link')}</div></div>
    <div class="mh-editor">${fields
      .map(([title, rows], i) => {
        const body = rows
          .filter(([key]) => Object.hasOwn(config.values, key))
          .map(([key, name, detail, options]) => {
            const v = Object.hasOwn(draft, key) ? draft[key] : config.values[key]
            const editable = config.editable.includes(key) && !meta.readOnly
            const attr = `data-field="${key}" aria-label="${name}"`
            const input = !editable
              ? `<span class="mh-readonly">${esc(display(key, v))} · 只读</span>`
              : options
                ? `<select ${attr}>${Object.entries(options)
                    .map(([k, t]) => option(k, t, v))
                    .join('')}</select>`
                : typeof v === 'boolean'
                  ? `<span class="mh-switch"><input type="checkbox" role="switch" ${attr} ${v ? 'checked' : ''}><i></i></span>`
                  : `<input type="number" inputmode="numeric" min="0" max="65535" required step="1" ${attr} value="${esc(v)}">`
            return `<label class="mh-field" data-changed="${Object.hasOwn(draft, key)}"><span><b>${name}</b><small>${detail}</small></span>${input}</label>`
          })
          .join('')
        return body
          ? `<details class="mh-block" ${i === 0 || rows.some(([k]) => Object.hasOwn(draft, k)) ? 'open' : ''}><summary>${title}${icon('chevron', 16)}</summary>${body}</details>`
          : ''
      })
      .join(
        '',
      )}</div><div class="mh-save" hidden><span id="mh-dirty"></span><div class="mh-tools">${button('discard', '放弃更改') + button('submit', '核对并应用', 'check', 'primary')}</div></div>`
    reflect()
  }
  function reflect() {
    change('[data-mh=tab][data-value=config]', panes.config + (dirty() ? ' · ' + dirty() : ''))
    const bar = $m('.mh-save')
    if (bar) {
      bar.hidden = !dirty()
      change('#mh-dirty', dirty() + ' 项更改')
    }
    modesState()
  }
  function edit(input) {
    const key = input.dataset.field
    if (!key || !config?.editable.includes(key)) return
    const value =
      input.type === 'checkbox'
        ? input.checked
        : input.type === 'number'
          ? input.value === ''
            ? ''
            : input.valueAsNumber
          : input.value
    if (config.values[key] === value) delete draft[key]
    else draft[key] = value
    input.closest('.mh-field').dataset.changed = Object.hasOwn(draft, key)
    reflect()
  }
  function submit(changes) {
    if (delayRun) return toast('请先完成或停止测速')
    if (!config || !Object.keys(changes).length || writing) return
    const before = config
    const rows = Object.entries(changes)
    const danger = rows.some(
      ([key]) => key.includes('port') || key.startsWith('tun.') || key === 'allow-lan',
    )
    const body = rows
      .map(
        ([key, v]) =>
          `<div class="mh-diff"><b>${esc(fieldMap.get(key)[1])}</b><span>${esc(display(key, before.values[key]))} → ${esc(display(key, v))}</span></div>`,
      )
      .join('')
    confirm(
      '应用运行参数',
      body +
        `<p>${danger ? '端口、局域网和 TUN 调整可能中断远程访问或改变可访问范围，请确认有其他连接方式。' : '仅对当前运行中的核心生效。'}保存后将重新读取参数并核对。</p>`,
      '确认应用',
      async () => {
        const updated = await request('config', { revision: before.revision, changes, confirm: true })
        revert = {
          revision: updated.revision,
          changes: Object.fromEntries(Object.keys(changes).map((k) => [k, before.values[k]])),
        }
        config = updated
        draft = {}
        note()
        if (tab === 'config') paintConfig()
        reflect()
        if (changes.mode === 'global' && groups?.groups.some((g) => g.name === 'GLOBAL')) {
          groupName = 'GLOBAL'
          queries.groups = ''
          if (tab === 'groups') paintGroups()
        }
        return '参数已应用并核对'
      },
      danger,
    )
  }
  function setup() {
    if (delayRun) return toast('请先完成或停止测速')
    if (dirty()) return toast('请先保存或放弃运行参数')
    const port = meta.port > 0 ? meta.port : 9090
    popup(
      '连接本机控制器',
      `<p>与「网络质量」共用连接。${meta.port ? '更换控制器或密钥会清除自动选线设置和节点测速记录。' : '端口对应 external-controller，只连接本机 127.0.0.1。'}</p>
  ${meta.verge ? `<label>连接方式<select name="transport"><option value="http">本机控制端口</option><option value="pipe" ${meta.port === -1 ? 'selected' : ''}>Clash Verge 本机管道</option></select></label>` : ''}
  <div id="mh-http" ${meta.port === -1 && meta.verge ? 'hidden' : ''}><label>控制端口<input required type="number" name="port" value="${port}" min="1" max="65535"></label>
   <label>访问密钥<input type="password" name="secret" autocomplete="off" maxlength="2048" placeholder="${meta.hasSecret ? '同一端口留空沿用原密钥' : '未配置密钥可留空'}"></label></div>
  ${meta.port ? button('disconnect', '解除关联', 'link') : ''}`,
      '验证并连接',
      async (f) => {
        const pipe = f.get('transport') === 'pipe'
        const next = pipe ? -1 : Number(f.get('port')),
          secret = pipe ? '' : f.get('secret')
        await connect({
          port: next,
          secret,
          reuse: !!(!pipe && !secret && meta.port === next && meta.hasSecret),
        })
      },
    )
    const select = modal.querySelector('[name=transport]')
    if (select)
      select.onchange = () => {
        const hidden = select.value === 'pipe'
        modal.querySelector('#mh-http').hidden = hidden
        modal.querySelector('[name=port]').disabled = hidden
      }
    const disconnect = modal.querySelector('[data-mh=disconnect]')
    if (disconnect)
      disconnect.onclick = () =>
        popup(
          '解除控制器关联',
          '<p>Orbit 将清除这台设备上的控制器密钥、测速记录和自动切换设置。Mihomo 将继续运行。</p>',
          '确认解除',
          () => connect(null),
          true,
        )
  }
  async function connect(data) {
    if (writing) return
    const active = session,
      form = modal.open && modal.querySelector('form')
    writing = true
    try {
      await api('network/' + (data ? 'connect' : 'disconnect'), data || {}, session.signal)
      if (active !== session) return
      if (form?.isConnected) modal.close()
      toast(data ? '已连接 Mihomo' : '已解除关联')
      return show(root)
    } catch (e) {
      if (form?.isConnected) form.querySelector('.form-error').textContent = e.message
      else if (active === session) toast(e.message, true)
    } finally {
      if (active === session) writing = false
    }
  }
  function updateConnections(delay = 0) {
    if (!saving() && live?.matched === undefined) return paintConnections()
    cancelPoll()
    if (!paused && !document.hidden) timer = setTimeout(poll, delay)
  }
  function filterRows() {
    if (tab === 'groups') paintNodes()
    if (tab === 'rules') paintRuleRows()
    if (tab === 'connections') updateConnections(250)
  }
  function onInput(e) {
    const input = e.target
    if (input.id === 'mh-search') {
      queries[tab] = input.value
      maxRows = 50
      filterRows()
    }
    if (input.dataset.field) edit(input)
  }
  function onChange(e) {
    const input = e.target
    if (input.id === 'mh-sort') {
      sort = input.value
      paintNodes()
    }
    if (input.id === 'mh-target') {
      target = input.value
      paintNodes()
    }
    if (input.id === 'mh-connection-order') {
      connectionOrder = input.value
      updateConnections()
    }
    if (input.id === 'mh-filter') {
      filter = input.value
      maxRows = 50
      paintRuleRows()
    }
    if (input.dataset.field) edit(input)
  }
  function onClick(e) {
    const b = e.target.closest('[data-mh]')
    if (!b || b.disabled || writing) return
    const { mh, value, name, index } = b.dataset
    switch (mh) {
      case 'unlock':
        return programs.access(() => show(root))
      case 'reload':
        return show(root)
      case 'setup':
        return setup()
      case 'pipe':
        return connect({ port: -1 })
      case 'tab':
        return goTab(value)
      case 'connections':
        return goTab('connections')
      case 'refresh':
        return refresh()
      case 'pause':
        paused = !paused
        cancelPoll()
        b.classList.toggle('paused', paused)
        change('#mh-pause', paused ? '已暂停' : '实时更新')
        if (!paused) poll()
        return
      case 'group':
        if (delayRun) return toast('请先停止测速')
        groupName = groups.groups[index].name
        maxRows = 50
        queries.groups = ''
        paintGroups()
        $m('[data-mh=group][aria-pressed=true]')?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
        return
      case 'test':
        return testDelay()
      case 'one':
        return testDelay(name)
      case 'select':
        return select(name)
      case 'more':
        if (tab === 'connections') {
          maxRows = Math.min(maxRows + 50, 500)
          return updateConnections()
        }
        maxRows += 50
        return filterRows()
      case 'close':
        return closeOne(b.dataset.id)
      case 'provider':
        return updateProvider(index)
      case 'undo':
        if (dirty()) return toast('请先放弃未保存的参数')
        if (revert && revert.revision === config.revision) return submit({ ...revert.changes })
        return
      case 'discard':
        draft = {}
        reflect()
        paintConfig()
        return readConfig(true)
      case 'mode':
        if (config.values.mode !== value) return submit({ mode: value })
        return
      case 'submit':
        for (const el of root.querySelectorAll('[data-field][type=number]')) {
          if (
            !el.validity.valid ||
            (el.dataset.field === 'tun.mtu' && el.valueAsNumber > 0 && el.valueAsNumber < 1280)
          ) {
            el.closest('details').open = true
            el.focus()
            return toast(
              el.dataset.field === 'tun.mtu'
                ? 'MTU 需为 0 或 1280 至 65535'
                : '端口需为 0 至 65535 的整数',
              true,
            )
          }
        }
        return submit({ ...draft })
    }
  }
  return { show, hide, refresh, bandwidthChanged }
})()
