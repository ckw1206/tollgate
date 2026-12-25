import { afterEach, describe, expect, it, vi } from 'vitest'
import { api, ApiError, apiStream, fmtTokens, fromMicros, fromNanos, num, parseSSE, safePath, setTimeZone, toMicros, toNanos, TZ_KEY, usd, viewZone, when, whenShort } from './api'

// A text/event-stream Response whose body arrives in the given chunks.
const sseResponse = (chunks: (string | Uint8Array)[]) =>
  new Response(
    new ReadableStream<Uint8Array>({
      start(controller) {
        const enc = new TextEncoder()
        for (const c of chunks) controller.enqueue(typeof c === 'string' ? enc.encode(c) : c)
        controller.close()
      },
    }),
    { status: 200, headers: { 'content-type': 'text/event-stream' } },
  )

// Answers every fetch with this response and records the calls.
const stubFetch = (status: number, body: string) => {
  const mock = vi.fn().mockImplementation(async () => new Response(status === 204 ? null : body, { status }))
  vi.stubGlobal('fetch', mock)
  return mock
}

describe('api', () => {
  afterEach(() => vi.unstubAllGlobals())

  it('sends the JSON content type on every method, DELETE included (the CSRF check needs it)', async () => {
    const fetchMock = stubFetch(200, '{"id":"k1"}')
    expect(await api('/console/api/v1/keys')).toEqual({ id: 'k1' })
    await api('/console/api/v1/keys', { method: 'POST', body: { alias: 'a' } })
    await api('/console/api/v1/keys/k1', { method: 'DELETE' })
    const base = { credentials: 'same-origin', headers: { 'Content-Type': 'application/json' } }
    expect(fetchMock.mock.calls).toEqual([
      ['/console/api/v1/keys', { ...base, method: 'GET', body: undefined }],
      ['/console/api/v1/keys', { ...base, method: 'POST', body: '{"alias":"a"}' }],
      ['/console/api/v1/keys/k1', { ...base, method: 'DELETE', body: undefined }],
    ])
  })

  it('returns null for an empty body', async () => {
    stubFetch(204, '')
    expect(await api('/console/api/v1/keys/k1', { method: 'DELETE' })).toBeNull()
  })

  it.each([
    ['a 4xx shows the server message', 409, '{"error":{"message":"already exists","code":"conflict"}}', 'already exists', 'conflict'],
    ['a 5xx never shows its details', 500, '{"error":{"message":"pq: secret detail","code":"internal_error"}}', 'internal error', 'internal_error'],
    ['a proxy error page is not parsed', 502, '<html>Bad gateway</html>', 'internal error', undefined],
  ])('%s', async (_, status, body, message, code) => {
    stubFetch(status, body)
    const failed = api('/console/api/v1/keys')
    await expect(failed).rejects.toBeInstanceOf(ApiError)
    await expect(failed).rejects.toMatchObject({ status, message, code })
  })

  it('sends an expired session to sign in, but keeps the error of the sign-in form itself', async () => {
    const assign = vi.fn()
    vi.stubGlobal('window', { location: { pathname: '/keys', search: '', assign } })
    stubFetch(401, '{"error":{"message":"invalid email or password","code":"invalid_credentials"}}')
    await expect(api('/auth/login', { method: 'POST', body: {} })).rejects.toMatchObject({ message: 'invalid email or password' })
    expect(assign).not.toHaveBeenCalled()
    await expect(api('/console/api/v1/keys')).rejects.toMatchObject({ status: 401, message: 'signed out' })
    expect(assign).toHaveBeenCalledExactlyOnceWith('/login?from=%2Fkeys')
  })
})

// ?from= is attacker-controlled: only a path on this origin may be followed after sign-in.
describe('safePath', () => {
  it.each([
    ['/keys?a=b#c', '/keys?a=b#c'],
    ['//evil.example', '/'],
    ['/\\evil.example', '/'],
    ['https://evil.example', '/'],
    ['javascript:alert(1)', '/'],
    ['', '/'],
    [null, '/'],
  ])('%s -> %s', (from, want) => {
    expect(safePath(from)).toBe(want)
  })
})

describe('money', () => {
  it('shows cents, and six decimals below one cent', () => {
    expect([0, 1.5e9, 1e7, 9_999_000, 7_000, -5e6].map(usd)).toEqual(['$0.00', '$1.50', '$0.01', '$0.009999', '$0.000007', '$-0.005000'])
  })
  it('converts typed dollars to whole nano- and micro-USD and back', () => {
    expect(toNanos('0.0075')).toBe(7_500_000)
    expect(toNanos('2.01')).toBe(2_010_000_000) // 2.01 * 1e9 is 2009999999.9999998 in floats
    expect(toMicros('2.5')).toBe(2_500_000)
    expect(toMicros('2.01')).toBe(2_010_000)
    expect([toNanos(''), toMicros('')]).toEqual([0, 0])
    expect([fromNanos(7_500_000), fromMicros(2_500_000)]).toEqual(['0.0075', '2.5'])
  })
  it('an empty limit field means no limit, not zero', () => {
    expect([num(''), num('  '), num('0'), num('60')]).toEqual([null, null, 0, 60])
  })
})

describe('apiStream', () => {
  afterEach(() => vi.unstubAllGlobals())

  const signal = () => new AbortController().signal

  it('throws ApiError with the server message and code on non-2xx JSON', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response(
          JSON.stringify({ error: { message: 'daily budget exceeded', type: 'api_error', code: 'budget_exceeded' } }),
          { status: 429, headers: { 'content-type': 'application/json' } },
        ),
      ),
    )
    const promise = apiStream('/console/api/v1/playground/chat/completions', { model: 'm' }, () => {}, signal())
    await expect(promise).rejects.toBeInstanceOf(ApiError)
    await expect(promise).rejects.toMatchObject({
      status: 429,
      message: 'daily budget exceeded',
      code: 'budget_exceeded',
    })
  })

  it('keeps the server message for a 5xx that carries a gateway error code', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify({ error: { message: 'upstream exploded', type: 'api_error', code: 'upstream_error' } }), {
          status: 502,
          headers: { 'content-type': 'application/json' },
        }),
      ),
    )
    await expect(apiStream('/console/api/v1/playground/chat/completions', { model: 'm' }, () => {}, signal())).rejects.toMatchObject({
      status: 502,
      message: 'upstream exploded',
      code: 'upstream_error',
    })
  })

  it('still labels a plain 5xx without a code as internal error', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify({ error: { message: 'boom' } }), {
          status: 500,
          headers: { 'content-type': 'application/json' },
        }),
      ),
    )
    await expect(apiStream('/console/api/v1/playground/chat/completions', { model: 'm' }, () => {}, signal())).rejects.toMatchObject({
      status: 500,
      message: 'internal error',
    })
  })

  it('feeds each SSE event as it completes and stops at [DONE]', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        sseResponse([
          'data: {"n":1}', // incomplete: held in rest until the next chunk
          '\n\ndata: {"n":2}\n\ndata: [DONE]\n\n',
          'data: {"late":true}\n\n', // after [DONE]: never delivered
        ]),
      ),
    )
    const seen: unknown[] = []
    const out = await apiStream('/console/api/v1/playground/chat/completions', { model: 'm' }, (d) => seen.push(d), signal())
    expect(out.status).toBe(200)
    expect(seen).toEqual([{ n: 1 }, { n: 2 }])
  })

  it('keeps a multi-byte character whole when the network splits it', async () => {
    const bytes = new TextEncoder().encode('data: {"t":"閘🚦"}\n\n')
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(sseResponse([...bytes].map((b) => new Uint8Array([b])))))
    const seen: unknown[] = []
    await apiStream('/console/api/v1/playground/chat/completions', { model: 'm' }, (d) => seen.push(d), signal())
    expect(seen).toEqual([{ t: '閘🚦' }])
  })

  it('calls onEvent once for a 2xx JSON body', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ id: 'cmpl-1', choices: [] }), {
        status: 200,
        headers: { 'content-type': 'application/json' },
      }),
    )
    vi.stubGlobal('fetch', fetchMock)
    const seen: unknown[] = []
    const out = await apiStream(
      '/console/api/v1/playground/chat/completions',
      { model: 'm', stream: false },
      (d) => seen.push(d),
      signal(),
    )
    expect(out.status).toBe(200)
    expect(seen).toEqual([{ id: 'cmpl-1', choices: [] }])
    expect(fetchMock).toHaveBeenCalledWith(
      '/console/api/v1/playground/chat/completions',
      expect.objectContaining({
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ model: 'm', stream: false }),
      }),
    )
  })

  it('flushes a final event that lacks its trailing blank line', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(sseResponse(['data: {"n":1}\n\n', 'data: {"n":2}'])))
    const seen: unknown[] = []
    await apiStream('/console/api/v1/playground/chat/completions', { model: 'm' }, (d) => seen.push(d), signal())
    expect(seen).toEqual([{ n: 1 }, { n: 2 }])
  })

  it('throws ApiError on a 2xx body that is not valid JSON', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response('<html>proxy error</html>', { status: 200, headers: { 'content-type': 'application/json' } }),
      ),
    )
    await expect(apiStream('/console/api/v1/playground/chat/completions', {}, () => {}, signal())).rejects.toMatchObject({
      status: 200,
      message: 'invalid JSON from server',
    })
  })

  it('redirects to /login on 401, same as api()', async () => {
    const assign = vi.fn()
    vi.stubGlobal('window', { location: { pathname: '/playground', search: '?a=b', assign } })
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('', { status: 401 })))
    await expect(apiStream('/console/api/v1/playground/chat/completions', {}, () => {}, signal())).rejects.toMatchObject({
      status: 401,
      message: 'signed out',
    })
    expect(assign).toHaveBeenCalledWith('/login?from=%2Fplayground%3Fa%3Db')
  })
})

describe('parseSSE', () => {
  it('extracts a complete event, rest empty', () => {
    expect(parseSSE('data: {"a":1}\n\n')).toEqual({ events: ['{"a":1}'], rest: '' })
  })

  it('holds a payload split across chunk boundaries', () => {
    const first = parseSSE('data: {"a":')
    expect(first).toEqual({ events: [], rest: 'data: {"a":' })
    const second = parseSSE(first.rest + '1}\n\n')
    expect(second).toEqual({ events: ['{"a":1}'], rest: '' })
  })

  it('handles [DONE] and several events in one chunk', () => {
    expect(parseSSE('data: {"a":1}\n\ndata: {"b":2}\n\ndata: [DONE]\n\n')).toEqual({
      events: ['{"a":1}', '{"b":2}', '[DONE]'],
      rest: '',
    })
  })

  it('keeps a trailing partial event for the next chunk', () => {
    expect(parseSSE('data: {"a":1}\n\ndata: {"b":')).toEqual({ events: ['{"a":1}'], rest: 'data: {"b":' })
  })

  it('joins multi-line data, strips one space, skips comments and data-less events', () => {
    expect(parseSSE(': ping\ndata:line1\ndata: line2\n\n\nevent: x\n\n')).toEqual({
      events: ['line1\nline2'],
      rest: '',
    })
  })

  it('accepts CRLF framing', () => {
    expect(parseSSE('data: {"a":1}\r\n\r\n')).toEqual({ events: ['{"a":1}'], rest: '' })
  })
})

// Contract C3 (pinned). The rule is the spec; these values freeze it, including the
// boundary cases where toFixed(1) carries into the next unit (999999 -> "1000K").
describe('fmtTokens', () => {
  it.each([
    [0, '0'],
    [950, '950'],
    [999, '999'],
    [1000, '1K'],
    [1200, '1.2K'],
    [9900, '9.9K'],
    [100000, '100K'],
    [3400000, '3.4M'],
    [999999, '1000K'],
    [1000000, '1M'],
    [999999999, '1000M'],
    [1200000000, '1.2B'],
    [1000000000, '1B'],
  ])('fmtTokens(%i) === %s', (n, want) => {
    expect(fmtTokens(n)).toBe(want)
  })
})

describe('when', () => {
  afterEach(() => {
    setTimeZone('')
    vi.unstubAllGlobals()
  })
  it('formats in the picked time zone and names it', () => {
    setTimeZone('Asia/Tokyo')
    expect(when('2026-11-04T22:06:30Z')).toMatch(/11\/5\/2026, 7:06:30\sAM GMT\+9/)
  })
  it('whenShort follows the same pick, on a 24-hour clock', () => {
    setTimeZone('Asia/Tokyo')
    expect(viewZone()).toBe('Asia/Tokyo')
    expect(whenShort('2026-11-04T15:06:30Z')).toBe('Nov 5, 00:06 GMT+9')
  })
  it('a missing time is a dash', () => {
    expect([when(null), when(''), whenShort(undefined)]).toEqual(['—', '—', '—'])
  })
  it('falls back to the browser zone when Intl rejects the stored zone', () => {
    setTimeZone('Local')
    expect(when('2026-11-04T22:06:30Z')).toMatch(/2026/)
  })
  it('remembers the pick and clears it for the browser zone', () => {
    const m = new Map<string, string>()
    vi.stubGlobal('localStorage', { getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => m.set(k, v), removeItem: (k: string) => m.delete(k) })
    setTimeZone('Asia/Tokyo')
    expect(localStorage.getItem(TZ_KEY)).toBe('Asia/Tokyo')
    setTimeZone('')
    expect(localStorage.getItem(TZ_KEY)).toBeNull()
  })
})
