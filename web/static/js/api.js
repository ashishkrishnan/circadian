export class SignedOut extends Error {}

export async function api(method, path, body) {
  const init = { method, headers: { 'X-Circadian': '1' }, credentials: 'same-origin' };
  if (body !== undefined) {
    init.headers['Content-Type'] = 'application/json';
    init.body = JSON.stringify(body);
  }
  let resp;
  try {
    resp = await fetch(path, init);
  } catch (err) {
    throw new Error('circadian cannot be reached');
  }
  let data = null;
  try {
    data = await resp.json();
  } catch (err) {
    data = null;
  }
  if (resp.status === 401 && path !== '/api/login' && path !== '/api/setup') throw new SignedOut('signed out');
  if (!resp.ok) throw new Error((data && data.error) || resp.statusText || 'request failed');
  return data;
}

// listen opens the live event stream. It reconnects by itself.
export function listen(handlers) {
  const source = new EventSource('/api/events');
  for (const [name, fn] of Object.entries(handlers)) {
    source.addEventListener(name, (e) => fn(JSON.parse(e.data)));
  }
  return () => source.close();
}
