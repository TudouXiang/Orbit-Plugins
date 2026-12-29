// Loaded on demand by the workbench. Only the active view polls the local CLI.
const tailnetDesk = (() => {
  const esc = escapeText
  const switches = {
    'allow-lan': ['allowLAN', '允许访问本地局域网', '使用出口时仍可访问身边的打印机和 NAS。'],
    'accept-dns': ['acceptDNS', '使用 Tailscale DNS', '使用此网络配置的域名解析与 MagicDNS。'],
    'accept-routes': ['acceptRoutes', '接受子网路由', '通过同网设备访问它们提供的其他网段。'],
    'shields-up': ['shieldsUp', '屏蔽入站连接', '阻止其他设备通过 Tailscale 主动连接本机。'],
    'advertise-exit': ['advertiseExit', '将本机设为出口节点', '让其他设备经本机上网，需要管理员批准。'],
  }
  const find = (selector) => root.querySelector(selector)
  const action = (name) => find('[data-tn="' + name + '"]')
  const copyButton = (value) => value
    ? `<button type="button" class="tn-copy" data-tn="copy" data-value="${esc(value)}" title="复制 ${esc(value)}"><span>${esc(value)}</span>${icon('copy', 13)}</button>`
    : ''
  const option = (name) => {
    const [, title, note] = switches[name]
    return `<button type="button" data-tn="${name}" class="tn-pref ts" role="switch" aria-checked="false" aria-label="${title}" aria-describedby="tn-${name}-note">
      <span><strong>${title}</strong><small id="tn-${name}-note">${note}</small></span><i class="switch"></i></button>`
  }
  const label = (p) => p.name || p.dns || p.ip || p.ipv6
  const relations = {
    owner: ['本人设备', '与当前设备属于同一账号'],
    shared: ['共享访客', '由其他账号通过设备共享接入'],
    tagged: ['标签设备', '由标签管理，不能据此认定账号归属'],
    expired: ['共享已过期', '不再具有共享访问权限'],
    other: ['其他设备', '其他账号或身份未确认'],
  }
  const relation = (p) => relations[p.relation] || relations.other
  const kindOf = (p) => relations[p.relation] ? p.relation : 'other'
  const relationOrder = ['owner', 'shared', 'tagged', 'other', 'expired']
  const platform = (os) => ({ windows: 'Windows', linux: 'Linux', android: 'Android' })[os] || os
  const bytes = (value) => {
    if (!Number.isFinite(value)) return '—'
    const i = Math.min(4, Math.floor(Math.log2(Math.max(1, value)) / 10))
    return (value / 1024 ** i).toFixed(i ? 1 : 0) + ' ' + ['B', 'KiB', 'MiB', 'GiB', 'TiB'][i]
  }

  let root, session, timer, model, reading, writing, limit, relationFilter
  const markup = new WeakMap()
  function replace(target, html) {
    const el = find(target)
    if (markup.get(el) === html) return
    markup.set(el, html)
    el.innerHTML = html
  }

  function hide() {
    clearTimeout(timer)
    session?.abort()
    session = root = model = null
  }

  function show(el) {
    hide()
    root = el
    reading = writing = false
    limit = 40
    if (state.preview) {
      root.innerHTML = '<p class="notice">只读预览中无法管理 Tailscale。</p>'
      return
    }
    session = new AbortController()
    const opts = { signal: session.signal }
    root.addEventListener('click', onClick, opts)
    if (!state.remoteOwner && !state.pairedByLogin && !sessionStorage.orbitOperator) {
      root.innerHTML = `<div class="lab-foot">查看同网设备和修改本机网络需要操作权限。
        <button type="button" class="lab-button primary" data-tn="unlock">${icon('lock', 15)}解锁 Tailscale</button></div>`
      return
    }
    root.innerHTML = `
      <div class="tn-bar">
        <div id="tn-host" role="status">正在读取本机 Tailscale…</div>
        <div class="tn-tools">
          <a href="#tailscale" class="lab-doc">${icon('link', 15)}端口共享</a>
          <button type="button" data-tn="refresh" class="lab-button" title="刷新 Tailscale 状态" aria-label="刷新 Tailscale 状态">${icon('refresh', 16)}</button>
          <span id="tn-power"></span>
        </div>
      </div>
      <div id="tn-error" role="alert" hidden></div>
      <div id="tn-warning" hidden></div>
      <div id="tn-body" hidden>
        <div class="tn-controls">
          <section>
            <div class="tn-title"><h2>出口节点</h2><span id="tn-route"></span></div>
            <div id="tn-exits" role="group" aria-label="选择出口节点"></div>
            <p id="tn-hint"></p>
            ${option('allow-lan')}
          </section>
          <section>
            <div class="tn-title"><h2>本机设置</h2></div>
            ${Object.keys(switches).slice(1).map(option).join('')}
          </section>
        </div>
        <section class="tn-devices">
          <div class="tn-title"><h2>同网设备</h2><span id="tn-count"></span>
            <span id="tn-filter" role="group" aria-label="按设备身份筛选"></span>
          </div>
          <div class="tn-find">
            <label class="lab-search">${icon('search', 15)}<input id="tn-search" type="search" aria-label="搜索设备" placeholder="搜索设备、IP 或系统"></label>
          </div>
          <div id="tn-peers"></div>
          <p class="tn-class-note">按 Tailscale 身份分类，不代表访问授权。实际能否访问取决于共享范围和 Tailscale 访问规则。</p>
          <button type="button" data-tn="more" class="lab-doc" hidden>显示更多设备 ${icon('chevron', 14)}</button>
        </section>
      </div>`
    find('#tn-search').oninput = () => {
      limit = 40
      paintPeers()
    }
    relationFilter = 'all'
    find('#tn-filter').onclick = (event) => {
      const button = event.target.closest('button[data-relation]')
      if (!button) return
      relationFilter = button.dataset.relation
      limit = 40
      paintPeers()
    }
    document.addEventListener('visibilitychange', () => {
      clearTimeout(timer)
      if (!document.hidden) load()
    }, opts)
    return load()
  }

  function identity(d) {
    const status = { Stopped: '已断开', NeedsLogin: '需要登录', NeedsMachineAuth: '等待批准', Starting: '正在连接', Running: '网络离线' }
    const running = d.state === 'Running' || d.state === 'Starting'
    const blocked = d.remote || state.remoteOwner
    const info = [platform(d.os), d.version && 'Tailscale ' + d.version.split('-t')[0], blocked && '远程管理'].filter(Boolean).join(' · ')
    const addresses = [...new Set([d.ip, d.ipv6, d.dns].filter(Boolean))]
    replace('#tn-host', `<span class="tn-symbol">${icon('tailscale', 27)}</span><div>
      <div class="tn-hostname"><strong>${esc(d.name || '本机')}</strong><span class="tn-status" data-online="${!!d.online}">${d.online ? '已连接' : status[d.state] || '未连接'}</span></div>
      <div class="tn-detail">${esc(info)}${addresses.map(copyButton).join('')}</div></div>`)
    replace('#tn-power', running
      ? `<button type="button" data-tn="disconnect" class="lab-button" ${blocked ? 'disabled title="远程管理期间不能断开本机连接"' : ''}>${icon('power', 15)}断开连接</button>`
      : d.state === 'Stopped' && d.canConnect !== false ? `<button type="button" data-tn="connect" class="lab-button primary">${icon('power', 15)}连接</button>` : '')
    const warning = [
      d.warning,
      d.state === 'NeedsLogin' && '请先在本机的 Tailscale 客户端登录，再刷新此页。',
      d.state === 'NeedsMachineAuth' && '请在 Tailscale 管理后台批准此设备。',
      blocked && '为保留远程管理连接，请在本机操作断开连接或开启入站屏蔽。',
      !d.warning && !d.prefsKnown && '无法读取网络偏好，暂时不能更改出口和路由设置。',
    ].filter(Boolean).join(' ')
    find('#tn-warning').textContent = warning
    find('#tn-warning').hidden = !warning
  }

  function routing(d) {
    const selected = !!(d.exitNode || d.exitUnknown)
    const nodes = d.peers.filter((p) => p.exitNodeOption)
    const match = (p) => d.exitNode && (p.ip === d.exitNode || p.ipv6 === d.exitNode)
    const current = nodes.find(match)
    const enabled = d.online && d.prefsKnown
    const describe = (p) => [p.ip || p.ipv6, platform(p.os)].filter(Boolean).join(' · ')
    const row = (node, title, detail, on, usable, badge) => `
      <button type="button" data-tn="exit-node" data-node="${esc(node)}" aria-pressed="${!!on}" ${!enabled || !usable || on ? 'disabled' : ''}>
        <i>${on ? icon('check', 12) : ''}</i>
        <span><strong>${esc(title)}</strong><small>${esc(detail)}</small></span>
        <span class="tn-badge">${badge}</span>
      </button>`
    const unknown = !d.prefsKnown && !selected
    find('#tn-route').textContent = !d.online ? '尚未连接' : unknown ? '状态未知' : !selected ? '本机直连' :
      d.exitOffline ? '所选出口离线' : current?.online && current.relation !== 'expired' ? '经 ' + label(current) + ' 上网' : '所选出口不可用'
    replace('#tn-exits',
      row('', '不使用出口节点', '通过本机网络访问互联网', !selected && !unknown, true, '直连') +
      nodes.map((p) => row(p.ip || p.ipv6, label(p), describe(p), match(p),
        p.online && p.relation !== 'expired' && !d.advertiseExit && (p.ip || p.ipv6), p.relation === 'expired' ? '已过期' : p.online ? '在线' : '离线')).join(''))
    const text = !d.online ? '请先连接 Tailscale，再管理出口节点和网络设置。' :
      d.advertiseExit ? '本机正提供出口，关闭后可选择其他节点。' :
      selected && (d.exitOffline || d.exitUnknown || !current?.online || current?.relation === 'expired') ? '当前出口离线或不可用，公网访问可能中断。Orbit 不会擅自改线，请点「不使用出口节点」恢复直连，或手动选择其他在线节点。' :
      nodes.length ? '' : '还没有可用出口。在另一台设备上提供出口，并在管理后台批准。'
    find('#tn-hint').hidden = !text
    find('#tn-hint').textContent = text
    for (const [key, [field,, note]] of Object.entries(switches)) {
      const b = action(key)
      const disabled = key === 'allow-lan' && (!selected || d.exitUnknown || d.exitOffline || !current?.online || current?.relation === 'expired') ? '选择可用的在线出口后，可保留本地网络访问。' :
        key === 'advertise-exit' && selected && !d.advertiseExit ? '先切回本机直连，再向其他设备提供出口。' :
        key === 'shields-up' && (d.remote || state.remoteOwner) && !d.shieldsUp ? '远程管理期间无法开启，以免失去连接。' : ''
      b.disabled = !enabled || !!disabled
      b.classList.toggle('on', !!d[field] && d.prefsKnown)
      b.setAttribute('aria-checked', String(!!d[field] && d.prefsKnown))
      b.querySelector('small').textContent = disabled || note
    }
  }

  function paintPeers() {
    if (!model) return
    const term = find('#tn-search').value.trim().toLowerCase()
    const peers = model.peers
    let kind = relationFilter || 'all'
    const types = {'all': peers.length}
    for (const p of peers) { const k = kindOf(p); types[k] = (types[k] || 0) + 1 }
    const counts = {'all': '全部', ...Object.fromEntries(Object.entries(relations).map(([key, [name]]) => [key, name]))}
    if (!Object.hasOwn(types, kind)) kind = 'all'
    replace('#tn-filter', Object.entries(counts).filter(([key]) => key === 'all' || key === kind || types[key]).map(([key, name]) =>
      `<button type="button" data-relation="${key}" aria-pressed="${kind === key}">${esc(name)}<span>${types[key]}</span></button>`).join(''))
    const found = peers.filter((p) => (kind === 'all' || kindOf(p) === kind) &&
      (!term || [p.name, p.dns, p.ip, p.ipv6, p.os, relation(p)[0]].join(' ').toLowerCase().includes(term)))
        .sort((a, b) => a.online !== b.online ? Number(b.online) - Number(a.online) : relationOrder.indexOf(a.relation) - relationOrder.indexOf(b.relation))
    find('#tn-count').textContent = peers.filter((p) => p.online).length + ' 在线 / ' + peers.length + ' 台'
    action('more').hidden = found.length <= limit
    const rows = found.slice(0, limit).map((p) => {
      const connection = !p.online ? '离线' : p.pathKind === 'lan' ? '局域网直连' :
        (p.pathKind === 'direct' || p.connection === 'direct' && !p.pathKind) ? '直连' :
        p.pathKind === 'peer-relay' || p.connection === 'peer-relay' ? '节点中继' :
        (p.pathKind === 'derp' || p.connection === 'relay') ? 'DERP' + (p.relay ? ' · ' + p.relay : '') : p.active ? '活跃 · 未确认路径' : '在线 · 未活跃'
      return `<div class="tn-peer">
        <div class="tn-device">${icon(p.os === 'windows' ? 'windows' : 'monitor', 18)}
          <span><strong>${esc(label(p))}</strong><small><span class="tn-relation" data-relation="${esc(p.relation || 'other')}">${esc(relation(p)[0])}</span>${p.os ? ' · ' + esc(platform(p.os)) : ''}${p.exitNodeOption ? ' · 出口节点' : ''}</small></span></div>
        <div>${copyButton(p.ip || p.ipv6) || '—'}</div>
        <span class="tn-status" data-online="${!!p.online}">${esc(connection)}</span>
        <span class="tn-bytes"><span>↓ ${bytes(p.rxBytes)}</span><span>↑ ${bytes(p.txBytes)}</span></span>
      </div>`
    }).join('')
    replace('#tn-peers', rows
      ? '<div class="tn-peer tn-legend"><span>设备名称</span><span>Tailscale IP</span><span>连接</span><span>接收 / 发送</span></div>' + rows
      : `<p class="notice">${term || kind !== 'all' ? '没有匹配的设备。' : '当前未发现其他设备。'}</p>`)
  }

  function paint(data) {
    if (!data || typeof data.state !== 'string') throw Error('未能读取 Tailscale 状态，请重新刷新。')
    model = { ...data, peers: data.peers || [] }
    find('#tn-error').hidden = true
    find('#tn-body').hidden = false
    identity(model)
    routing(model)
    paintPeers()
  }

  function fail(err) {
    const message = err.message.trim()
    const expired = /密钥|验证本机/.test(message)
    model = null
    find('#tn-body').hidden = find('#tn-warning').hidden = true
    find('#tn-error').hidden = false
    replace('#tn-host', '暂时无法管理本机 Tailscale')
    replace('#tn-power', '')
    replace('#tn-error', `<span>${esc(message || '本机 Tailscale 无响应，请检查服务后刷新。')}</span>
      ${expired ? '<button type="button" class="lab-button" data-tn="unlock">重新验证</button>' : ''}
      <a href="#plugins" class="lab-doc">插件管理${icon('arrow', 14)}</a>`)
  }

  function schedule() {
    clearTimeout(timer)
    const seconds = interval()
    if (seconds && model && !document.hidden) timer = setTimeout(load, seconds * 1000)
  }

  async function load() {
    if (!session || reading || writing || !find('#tn-body')) return
    if (modal.open) return schedule()
    const active = session
    action('refresh').disabled = true
    try {
      reading = api('tailscale', null, active.signal)
      const data = await reading
      if (active === session && !writing) paint(data)
    } catch (e) {
      if (active === session && !writing) fail(e)
    } finally {
      if (active === session) {
        reading = false
        action('refresh').disabled = false
        schedule()
      }
    }
  }

  async function apply(payload) {
    if (writing || !model) return
    const active = session
    writing = true
    clearTimeout(timer)
    root.setAttribute('aria-busy', 'true')
    root.inert = true
    try {
      // A background refresh may hold the CLI lock. Finish it before
      // posting, and never let its older snapshot replace the new state.
      if (reading) await reading
      if (active !== session) return
      const result = await api('tailscale', payload, active.signal)
      if (active === session) {
        paint(result)
        toast('已更新本机 Tailscale 状态')
        refresh(false, true)
      }
    } catch (e) {
      if (active === session) {
        toast(e.message, true)
        fail(e)
      }
    } finally {
      if (active === session) {
        root.inert = writing = false
        root.removeAttribute('aria-busy')
        schedule()
      }
    }
  }

  function onClick(event) {
    const btn = event.target.closest('button[data-tn]')
    if (!btn || btn.disabled || writing) return
    const key = btn.dataset.tn
    if (key === 'refresh') return load()
    if (key === 'unlock') {
      const active = session
      return programs.access(() => active === session && show(root))
    }
    if (!model) return
    if (key === 'copy') return copy(btn.dataset.value, btn)
    if (key === 'more') {
      limit += 40
      return paintPeers()
    }
    const active = session
    const payload = { action: key }
    function ask(title, text, accept, danger = false) {
      popup(title, '<p>' + esc(text) + '</p>', accept, () => {
        modal.close()
        if (active === session) apply({ ...payload, confirm: true })
      }, danger)
    }
    if (key === 'connect') return apply(payload)
    if (key === 'disconnect') return ask('断开 Tailscale？', '这台设备将暂时退出网络，其他设备无法继续访问它共享的服务。可以回到这里重新连接。', '断开连接', true)
    if (key === 'exit-node') {
      payload.node = btn.dataset.node
      const name = btn.querySelector('strong').textContent
      return payload.node
        ? ask('使用 ' + name + ' 作为出口？', '本机的互联网流量将通过 ' + payload.node + ' 转发，公网 IP 可能改变。只使用你信任的出口，切换时现有连接可能中断。', '使用此出口')
        : ask('恢复本机直连？', '本机将停止使用出口节点，恢复通过本地网络上网。现有连接可能中断。', '恢复直连')
    }
    if (!Object.hasOwn(switches, key)) return
    payload.enabled = !model[switches[key][0]]
    if (key === 'shields-up') return payload.enabled
      ? ask('屏蔽入站连接？', '其他设备将无法通过 Tailscale 主动连接本机，包括远程管理和共享服务。', '屏蔽入站', true)
      : ask('恢复入站连接？', '其他设备将可按现有 Tailscale 访问策略连接本机。', '恢复入站')
    if (key === 'advertise-exit') return payload.enabled
      ? ask('将本机设为出口节点？', '在 Tailscale 管理后台批准后，其他获准设备可通过本机上网，会使用本机带宽和公网 IP。', '提供出口')
      : ask('停止提供出口？', '正在通过这台设备上网的用户可能暂时失去网络连接。', '停止提供', true)
    return apply(payload)
  }
  return { show, hide, refresh: load }
})()
