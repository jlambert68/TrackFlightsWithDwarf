// Run only through the Go browser tests with their isolated loopback server.
import { spawn } from 'node:child_process'
import { setTimeout as sleep } from 'node:timers/promises'

const [url, profile, mode] = process.argv.slice(2)
if (!/^http:\/\/127\.0\.0\.1:\d+$/.test(url) || !profile) throw Error('Expected the temporary test server')
const chrome = spawn('google-chrome', [
  '--headless', '--remote-debugging-pipe', '--disable-background-networking',
  '--disable-default-apps', '--disable-sync', '--no-first-run', '--user-data-dir=' + profile, 'about:blank'
], { stdio: ['ignore', 'ignore', 'pipe', 'pipe', 'pipe'] })
let id = 0, pending = new Map(), buffer = '', stderr = ''
chrome.stderr.on('data', chunk => { stderr = (stderr + chunk).slice(-600) })
chrome.on('exit', () => { for (const { reject } of pending.values()) reject(Error(stderr)) })
chrome.stdio[4].setEncoding('utf8').on('data', chunk => {
  buffer += chunk
  let end
  while ((end = buffer.indexOf('\0')) >= 0) {
    const message = JSON.parse(buffer.slice(0, end))
    buffer = buffer.slice(end + 1)
    const p = pending.get(message.id)
    if (!p) continue
    pending.delete(message.id)
    if (message.error) p.reject(Error(message.error.message))
    else p.resolve(message.result)
  }
})
function call(method, params = {}, sessionId) {
  return new Promise((resolve, reject) => {
    pending.set(++id, { resolve, reject })
    chrome.stdio[3].write(JSON.stringify({ id, method, params, sessionId }) + '\0')
  })
}

async function exercisePositioning() {
  const get = selector => document.querySelector(selector)
  const button = name => [...document.querySelectorAll('button')].find(b => b.textContent.trim() === name)
  const until = async check => {
    for (let i=0; i<100; i++) {
      if (check()) return
      await new Promise(resolve => setTimeout(resolve, 50))
    }
    throw Error('Timed out waiting for ' + check + ' · ' + document.body.innerText.slice(0,500))
  }
  await until(() => get('dialog[open]'))
  if (!get('dialog').innerText.includes('24.5 m') || !get('dialog').innerText.includes('3.25 m')) throw Error('Missing saved heights')
  button('Use saved positioning').click()
  await until(() => get('input[name=IgnoreStartLimits]')?.disabled === false)
  const heights = () => get('input[name=Height]').valueAsNumber === 24.5 && get('input[name=markHeight]').valueAsNumber === 3.25
  await until(heights)
  button('Review saved positioning').click()
  await until(() => get('dialog[open]'))
  button('New positioning').click()
  await until(() => !get('dialog') && get('input[name=IgnoreStartLimits]')?.disabled)
  if (!heights() || get('input[name=markLongitude]').valueAsNumber !== 18.429870369441517) throw Error('Repositioning lost saved inputs')
  return 'Restored and reset landmark alignment without movement'
}

async function exerciseSounds() {
  const wait = ms => new Promise(resolve => setTimeout(resolve, ms))
  const button = name => [...document.querySelectorAll('button')].find(b => b.textContent.trim() === name)
  const until = async check => {
    for (let i=0; i<100; i++) {
      if (check()) return
      await wait(50)
    }
    throw Error('Timed out waiting for ' + check + ' · ' + JSON.stringify(notes))
  }
  // Observe real Web Audio nodes with simulated tracking and aircraft data.
  const notes = []
  const start = OscillatorNode.prototype.start
  OscillatorNode.prototype.start = function(...args) {
    const note = {time: Math.round(performance.now()), state: this.context.state}
    notes.push(note)
    // AudioParam.value is still the default frequency before rendering starts.
    setTimeout(() => { note.pitch = this.frequency.value }, 300)
    return start.apply(this, args)
  }
  const send = window.fetch.bind(window)
  let state = {State: 'Idle'}
  window.fetch = (url, opts) => {
    if (url.startsWith('/api/v1/flights/metadata?')) {
      const icao = new URL(url, location.href).searchParams.get('icao')
      if (icao === '461E1C') return Promise.resolve(Response.json({registration:'OH-LKM'}))
      if (icao === 'A10101') return Promise.resolve(Response.json({registration:'N100EX'}))
      return Promise.resolve(new Response(null, {status:503}))
    }
    if (url === '/api/v1/dwarf/autotrack/start') {
      if (JSON.parse(opts.body).PredictionSeconds !== 10) throw Error('Missing prediction window')
      state = {Job: 'sound-test', Running: true, State: 'Homing pitch'}
    }
    if (url === '/api/v1/dwarf/autotrack/stop') state = {State: 'Stopped'}
    if (url.startsWith('/api/v1/dwarf/autotrack')) return Promise.resolve(Response.json(state))
    return send(url, opts)
  }
  button('DWARF camera').click()
  await until(() => button('Start plane tracking')?.disabled === false)
  const toggle = () => document.querySelector('[name=trackingSounds]')
  if (!toggle()?.checked) throw Error('Tracking sounds should default on')
  for (const name of ['Latitude','Longitude','Height']) document.querySelector('[name='+name+']').value = '10'
  document.querySelector('[name=confirmed]').click()
  button('Start plane tracking').click()
  await until(() => button('Stop tracking'))
  await wait(1100)
  if (notes.length) throw Error('Unexpected calibration sound')
  const prediction = {Latitude:59.12345, Longitude:18.12345, Height:2200, TrackDeg:90, SpeedKnots:210, Seconds:1.5, Source:'Position history'}
  state = {...state, ShutterMS: 5, State: 'Waiting for fresh local SDR aircraft', Camera: {Azimuth:42, Elevation:20},
    Target: {ICAO:'A10101', Callsign:'JET402', Elevation:20, Azimuth:42, Age:1, Distance:6400, Prediction:prediction}, Candidates: [
    {ICAO:'A10101', Rank:1, Callsign:'JET402', Elevation:20, Distance:6400, Reason:'Nearest eligible aircraft'},
    {ICAO:'B10102', Rank:2, Elevation:35, Distance:7200, Reason:'Fresh fix takes priority', Age:5, SearchOnly:true, Prediction:{...prediction, Seconds:5.5}},
    {ICAO:'C10103', Rank:0, Reason:'Waiting for altitude'},
    {ICAO:'461E1C', Rank:0, Callsign:'', Reason:'Map only · no recent local SDR frames'},
  ]}
  await until(() => notes.length === 1)
  await until(() => document.querySelector('.target-order')?.innerText.includes('OH-LKM') &&
    document.querySelector('.plane-tracking .dwarf-camera-values')?.innerText.includes('JET402 · N100EX A10101'))
  const rows = [...document.querySelectorAll('.target-order tbody tr')]
  const aim = document.querySelector('.plane-tracking .dwarf-camera-values').innerText
  if (!aim.includes('59.12345°') || !aim.includes('90.0° · 210 kt') ||
      !rows[1]?.innerText.includes('Search only · Position history')) throw Error('Missing predicted aim or search status')
  if (rows.length !== 4 || !rows[0].innerText.includes('JET402 · N100EX') ||
      !rows[1].innerText.includes('7.20 km') || !rows[1].innerText.includes('B10102') ||
      !rows[2].innerText.includes('Waiting for altitude') || !rows[3].innerText.includes('461E1C') ||
      !rows[3].innerText.includes('OH-LKM') || !rows[3].innerText.includes('Map only')) {
    throw Error('Missing target order, registration or decision')
  }
  state.State = 'Aiming'
  button('Overview').click()
  await until(() => notes.length === 2)
  state = {...state, State: 'Detecting airplane', Locked: true}
  await until(() => notes.length === 3)
  state = {...state, State: 'Recording', Recording: true, Started: new Date().toISOString()}
  await until(() => notes.length === 5)
  const interval = i => notes[i].time - notes[i-1].time
  if (Math.abs(interval(1)-3000)>200 || Math.abs(interval(3)-1000)>200 || Math.abs(interval(4)-1000)>200 ||
      notes.some(n => n.state !== 'running') || !(notes[2].pitch > notes[0].pitch)) throw Error(JSON.stringify(notes))
  button('DWARF camera').click()
  await until(() => toggle()?.checked)
  toggle().click()
  await wait(1200)
  if (notes.length !== 5) throw Error('Mute failed')
  toggle().click()
  await until(() => notes.length === 6)
  state = {...state, State: 'Aiming', Locked: false, Recording: false}
  await until(() => notes.at(-1).pitch < notes[2].pitch * .75)
  button('Stop tracking').click()
  const count = notes.length
  await wait(3200)
  if (notes.length !== count) throw Error('Sound after stop')
  return notes
}

async function exercise(mode) {
  const simulation = mode === 'simulation'
  const directions = mode === 'directions' || mode === 'directions-tele'
  const finePair = mode === 'fine-tele' || simulation
  const fineAxis = directions ? null : mode === 'compare' ? 'Rotation' : 'Pitch'
  const useFine = axis => finePair || axis === fineAxis
  const steps = []
  const send = window.fetch.bind(window)
  window.fetch = (url, options) => {
    if (url === '/api/v1/dwarf/autotrack/joystick' && options?.method === 'POST') {
      const { Action, Fine } = JSON.parse(options.body)
      if (['right','left','up','down'].includes(Action)) {
        const axis = ['right','left'].includes(Action) ? 'Rotation' : 'Pitch'
        if (Fine !== (steps.length < 4 && useFine(axis))) throw Error('Unexpected step setting')
        steps.push([Action,Fine ? 'fine' : 'normal'])
      }
    }
    return send(url, options)
  }
  const wait = ms => new Promise(resolve => setTimeout(resolve, ms))
  const get = selector => document.querySelector(selector)
  const button = name => [...document.querySelectorAll('button')].find(b => b.textContent.trim() === name || b.ariaLabel === name)
  const status = () => fetch('/api/v1/dwarf/autotrack').then(r => r.json())
  const until = async (label, check) => {
    const attempts = label === 'direction results' ? (mode === 'level' || mode === 'fine-tele' ? 2500 : 500) : 180
    for (let i = 0; i < attempts; i++) {
      if (await check()) return
      const error = get('.plane-tracking [role=alert]')
      if (error) throw Error(label + ' · ' + error.textContent)
      await wait(100)
    }
    throw Error('Timeout ' + label + ' · ' + get('.plane-tracking [role=status]')?.textContent)
  }
  const click = async name => {
    await until(name, () => button(name) && !button(name).disabled)
    button(name).click()
  }
  const report = []
  const buildingBase = () => {
    const canvas = document.createElement('canvas')
    canvas.width = 960
    canvas.height = 540
    const ctx = canvas.getContext('2d')
    ctx.drawImage(get('.landmark-preview img'), 0, 0)
    const pixels = ctx.getImageData(0, 0, 960, 540).data
    let min = 960, max = 0, bottom = 0
    for (let i=0; i<pixels.length; i+=4) if (pixels[i]>128) {
      const x = (i / 4) % 960
      min = Math.min(min, x)
      max = Math.max(max, x)
      bottom = Math.floor(i / 3840) + 1
    }
    if (!bottom) throw Error('Missing simulated building')
    return [(min + max + 1) / 2, bottom]
  }
  const preview = async (label, rev) => {
    let src
    let lastBase
    await until(label, async () => {
      const state = await status()
      if (state.Joystick?.CheckingRotation && lastBase !== state.Joystick.Rotation) {
        lastBase = state.Joystick.Rotation
        report.push(['base', lastBase, state.Joystick.Pitch])
      }
      if (state.Joystick?.Revision !== rev || !state.Running || state.Recording || state.Locked) return false
      const img = get('.landmark-preview img')
      if (!img?.complete || img.naturalWidth !== 960 || img.naturalHeight !== 540) return false
      src = img.src
      return true
    })
    await until('live frame refresh', () => {
      const img = get('.landmark-preview img')
      return img?.complete && img.naturalWidth === 960 && img.src !== src
    })
    const j = (await status()).Joystick
    if (simulation && !j.Wide && !label.startsWith('preposition')) {
      const [center, bottom] = buildingBase()
      const expectedX = 480 - Math.round((j.Rotation - 157.3125) * 960 / 2.95)
      const expectedY = 270 + Math.round((j.Pitch - 83.9775) * 960 / 2.95)
      if (Math.abs(center-expectedX)>1 || Math.abs(bottom-expectedY)>1) throw Error('Image did not follow mount')
    }
    report.push([label, j.Wide ? 'wide' : 'tele', j.Rotation, j.Pitch, j.Ask, j.ShiftX, j.ShiftY])
    return j
  }
  await click('DWARF camera')
  await until('form', () => get('#align-landmark') && get('.plane-tracking [role=status]').textContent === 'Idle')
  if (!get('.landmark-setup')?.getClientRects().length || !get('#align-landmark')?.disabled) throw Error('Target setup must be visible and require clearance')
  if (simulation && !get('input[name=IgnoreStartLimits]')?.disabled) throw Error('Starting limit override requires a landmark')
  if (simulation) await until('landmark defaults', () =>
    Math.abs(get('input[name=markLatitude]').valueAsNumber - 58.234567890123) < 1e-12 &&
    Math.abs(get('input[name=markLongitude]').valueAsNumber - 17.234567890123) < 1e-12 &&
    get('input[name=markHeight]').valueAsNumber === 6)
  const lon = (12 - new Date().getUTCHours()) * 15
  const fields = {Latitude:59,Longitude:lon,Height:10,markLatitude:59.07182,markLongitude:lon,markHeight:0}
  for (const [name,value] of Object.entries(fields)) {
    const input = get('input[name=' + name + ']')
    input.value = value
    input.dispatchEvent(new Event('input',{bubbles:true}))
  }
  await click('Calculate bearing')
  await until('bearing', () => get('.landmark-setup dd'))
  const geometry = get('.landmark-setup dl').innerText
  const level = simulation || mode === 'level' || (mode === 'fine-tele' && get('input[name=raiseToLevel]'))
  if (level && !get('input[name=raiseToLevel]')?.checked) throw Error('Missing default lift')
  get('.travel-clearance input').click()
  get('input[name=confirmed]').click()
  await click('Open wide preview')
  try {
    let rev = 1
    const start = await preview('checking directions',rev)
    if (!start.Wide || start.Ask !== 'checking' || get('.landmark-aim') || button('Nudge up')) throw Error('Controls enabled during automatic movement')
    const initial = await preview('direction results',++rev)
    const verified = (await status()).VerifiedMotors
    if (!verified || !Number.isFinite(verified.rotation) || !Number.isFinite(verified.pitch) || initial.Referencing) throw Error('Missing verified motor positions')
    report.push(['verified references',verified.rotation,verified.pitch])
    if (!initial.RotationChecked || initial.CheckingRotation || ![0,3,-3].some(x => Math.abs(x-initial.RotationShift)<.002) || !get('.landmark-clearance')) throw Error('Missing base clearance result')
    report.push(['base clearance verified',initial.RotationShift])
    if (!initial.Wide || initial.Ask || steps.length || Math.abs(initial.Rotation-verified.rotation-initial.RotationShift)>.002 || (!level && Math.abs(initial.Pitch-verified.pitch)>.002)) throw Error('Automatic check did not restore the mount')
    const automatic = !!(initial.AzSign && initial.ElSign && initial.ShiftX && initial.ShiftY)
    if (automatic) await until('wide click ready', () => get('.landmark-aim'))
    else if (get('.landmark-aim')) throw Error('Click enabled with missing direction')
    if (mode === 'directions' || mode === 'level') {
      await click('Stop joystick')
      await until('stopped', async () => !(await status()).Running)
      if (!automatic) throw Error('Inconclusive automatic directions')
      return {steps,report}
    }
    if (!automatic || !initial.AzFromWide || !initial.ElFromWide) throw Error('Missing automatic wide directions')
    const tap = async (x,y) => {
      await until('click enabled', () => get('.landmark-aim') && get('.landmark-preview img')?.naturalWidth === 960)
      const surface = get('.landmark-aim')
      const box = surface.getBoundingClientRect()
      surface.dispatchEvent(new MouseEvent('click', { bubbles: true, detail: 1,
        clientX: Math.round(box.left + x), clientY: Math.round(box.top + y) }))
    }
    if (simulation) {
      get('.landmark-preview').style.width = '960px'
      await tap(...buildingBase())
    } else await click('Use telephoto')
    const teleView = await preview(simulation ? 'direct wide click' : 'Use telephoto',++rev)
    if (simulation) {
      if (!get('.landmark-steering input')?.checked) throw Error('Expected fine mode after direct click')
      await tap(...buildingBase())
      const tuned = await preview('first fine tuning',++rev)
      if (Math.abs(tuned.Rotation-initial.Rotation)>.002 || Math.abs(tuned.Pitch-initial.Pitch)>.002) throw Error('Failed initial target')
    }
    const checkWideDirections = j => {
      if (j.Wide || j.Ask || !j.AzFromWide || !j.ElFromWide ||
          j.AzSign !== initial.AzSign || j.ElSign !== initial.ElSign || !button('Recheck in wide view')) {
        throw Error('Telephoto lost wide directions or requested confirmation')
      }
    }
    checkWideDirections(teleView)
    if (!get('.landmark-steering input')?.checked) throw Error('Expected fine mode in telephoto')
    for (const [out,back,axis] of [['right','left','Rotation'],['up','down','Pitch']]) {
      const fine = get('.landmark-steering input')
      if (fine.checked !== useFine(axis)) fine.click()
      await wait(100)
      await click('Nudge ' + out)
      const moved = await preview(out,++rev)
      checkWideDirections(moved)
      const sign = axis === 'Rotation' ? initial.AzSign : initial.ElSign
      const travel = (moved[axis] - initial[axis]) * sign
      if (useFine(axis) && Math.abs(travel - 0.0075) > 0.002) throw Error('Fine travel ' + travel)
      if (!useFine(axis) && Math.abs(travel - 0.30) > 0.025) throw Error('Normal travel ' + travel)
      await click('Nudge ' + back)
      const returned = await preview(back,++rev)
      checkWideDirections(returned)
      if (Math.abs(returned[axis]-initial[axis]) > .002) throw Error('Did not return to starting position')
      if (directions || simulation) {
        const pixels = axis === 'Rotation' ? moved.ShiftX : moved.ShiftY
        const reverse = axis === 'Rotation' ? returned.ShiftX : returned.ShiftY
        if (!(pixels * reverse < 0)) throw Error('Inconclusive automatic directions')
      }
    }
    if (directions || mode === 'fine-tele') {
      await click('Stop joystick')
      await until('stopped', async () => !(await status()).Running)
      return {steps,report}
    }
    if (simulation) {
      await click('Recheck in wide view')
      const checked = await preview('wide recheck',rev += 2)
      if (!checked.Wide || checked.Ask || !checked.AzFromWide || !checked.ElFromWide ||
          Math.abs(checked.Rotation-initial.Rotation)>.002 || Math.abs(checked.Pitch-initial.Pitch)>.002) {
        throw Error('Wide direction recheck changed framing or lost direction')
      }
      await click('Use telephoto')
      checkWideDirections(await preview('verified telephoto',++rev))
    }
    if (simulation || mode === 'center') {
      // Render at half the JPEG size. Click a feature 24px right and 12px
      // above the center, then select the displaced building base to return.
      get('.landmark-preview').style.width = '480px'
      for (const sign of [1,-1]) {
        await until('center available', () => get('.landmark-aim') && get('.landmark-preview img')?.naturalWidth === 960)
        const surface = get('.landmark-aim')
        const box = surface.getBoundingClientRect()
        if (box.width !== 480 || box.height !== 270) throw Error('Unexpected image dimensions')
        surface.dispatchEvent(new MouseEvent('click', { bubbles: true, detail: 1,
          clientX: Math.round(box.left + box.width/2) + sign*12,
          clientY: Math.round(box.top + box.height/2) - sign*6 }))
        const result = await preview(sign === 1 ? 'offset click' : 'return click', ++rev)
        const x = sign === 1 ? .075*result.AzSign : 0, y = sign === 1 ? .0375*result.ElSign : 0
        if (Math.abs(result.Rotation - initial.Rotation - x) > .002 ||
            Math.abs(result.Pitch - initial.Pitch - y) > .002) throw Error('Click position mismatch')
      }
    }
    if (simulation || mode === 'wide') {
      const area = get('.landmark-preview')
      area.style.width = '960px'
      if (simulation) {
        // Put the building away from the crosshair, then click its base.
        if (get('.landmark-steering input').checked) get('.landmark-steering input').click()
        await wait(100)
        for (const dir of ['left','down','down','down','down']) {
          await click('Nudge ' + dir)
          await preview('preposition ' + dir,++rev)
        }
      }
      await click('Find in wide view')
      const wide = await preview('wide acquisition',++rev)
      const rect = wide.TeleRect
      if (!wide.Wide || !rect || !get('.landmark-footprint')) throw Error('Missing telephoto registration')
      if (simulation) {
        const [x,y] = buildingBase()
        if (y >= (rect.Y - rect.Height/2)*540) throw Error('Expected building above telephoto footprint')
        await tap(x,y)
      } else {
        // Use a point just inside the telephoto footprint for a small test move.
        if (rect.Width < .045 || rect.Height < .045) throw Error('Unexpected calibration')
        await tap(rect.X * 960 + 2, rect.Y * 540 - 2)
      }
      const tele = await preview('automatic telephoto',++rev)
      if (tele.Wide || !get('.landmark-reticle') || !get('.landmark-steering input')?.checked) throw Error('Telephoto fine controls unavailable')
      const dx = (tele.Rotation - initial.Rotation)*tele.AzSign
      const dy = (tele.Pitch - initial.Pitch)*tele.ElSign
      if (Math.abs(dx) > .2 || Math.abs(dy) > .2 || (!simulation && (dx <= 0 || dy <= 0))) throw Error('Unexpected wide correction')
      if (simulation) await tap(...buildingBase())
      else await tap(480 - dx*960/tele.FovX, 270 + dy*540/tele.FovY)
      const tuned = await preview('telephoto fine tuning',++rev)
      if (tuned.Wide || Math.abs(tuned.Rotation-initial.Rotation)>.002 || Math.abs(tuned.Pitch-initial.Pitch)>.002) throw Error('Fine tuning missed center')
    }
    await click('Save centered landmark')
    await until('alignment', async () => !(await status()).Running && get('.plane-tracking').innerText.includes('Centered landmark'))
    if (simulation) {
      const option = get('input[name=IgnoreStartLimits]')
      if (!option || option.checked || option.disabled) throw Error('Expected optional starting elevation override')
      const starts = []
      const previous = window.fetch
      window.fetch = async (url, opts) => {
        if (url === '/api/v1/dwarf/autotrack/start' && opts?.method === 'POST') {
          starts.push(JSON.parse(opts.body))
          return new Response(JSON.stringify(await status()), {status:202})
        }
        return previous(url, opts)
      }
      try {
        option.click()
        await click('Start plane tracking')
        await until('one-run override reset', () => starts.length === 1 && !option.checked && !option.disabled)
        await click('Start plane tracking')
        await until('default limits', () => starts.length === 2)
        if (!starts[0].UseSky || !starts[0].IgnoreStartLimits || starts[1].IgnoreStartLimits ||
            starts.some(r => r.MinElevation !== 10 || r.MaxElevation !== 80)) throw Error('Incorrect starting elevation override')
      } finally { window.fetch = previous }
    }
    if (steps.length !== (simulation ? 9 : 4)) throw Error('Unexpected movement request count')
    return {geometry,steps,report}
  } catch (e) {
    button('Stop joystick')?.click()
    throw Error(e.message + ' ' + JSON.stringify(report))
  }
}

try {
  const {targetId} = await call('Target.createTarget',{url:'about:blank'})
  const {sessionId} = await call('Target.attachToTarget',{targetId,flatten:true})
  const page = (method,params) => call(method,params,sessionId)
  await page('Page.navigate',{url})
  for (let i=0;i<100;i++) {
    await sleep(100)
    if ((await page('Runtime.evaluate',{expression:'!!document.querySelector("nav button")'})).result.value) break
  }
  const test = mode === 'sounds' ? exerciseSounds : mode === 'positioning' ? exercisePositioning : exercise
  const result = await page('Runtime.evaluate',{expression:'(' + test.toString() + ')(' + JSON.stringify(mode) + ')',userGesture:mode === 'sounds',awaitPromise:true,returnByValue:true})
  if (result.exceptionDetails) throw Error(result.exceptionDetails.exception?.description)
  console.log(result.result.value)
} finally {
  if (chrome.exitCode === null) await call('Browser.close').catch(() => chrome.kill())
}
