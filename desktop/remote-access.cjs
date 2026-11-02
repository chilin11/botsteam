'use strict';
function desktopAddresses(address = '0.0.0.0:8099') {
  const match = /^(127\.0\.0\.1|0\.0\.0\.0):([1-9][0-9]{0,4})$/.exec(address);
  if (!match || Number(match[2]) > 65535) throw new Error('BOTSTEAM_ADDR must be 0.0.0.0:PORT or 127.0.0.1:PORT');
  // Listening on the LAN must not send the desktop or private host bridge there.
  return { address, baseURL: `http://127.0.0.1:${match[2]}` };
}
function copyRemoteAccessToken(value, clipboard) {
  if (typeof value?.token !== 'string' || !/^bt_[0-9a-f]{64}$/.test(value.token)) throw new Error('Invalid remote access Token');
  clipboard.writeText(value.token);
  return { ok: true };
}
function copyRemoteConnection(value, clipboard) {
  if (typeof value?.url !== 'string' || value.url.length > 2048 || /[\\\s?#]/.test(value.url)) throw new Error('Invalid HTTPS connection address');
  let url;
  try { url = new URL(value.url); } catch { throw new Error('Invalid HTTPS connection address'); }
  if (url.protocol !== 'https:' || !url.hostname || url.username || url.password || !['', '/'].includes(url.pathname) || url.search || url.hash) throw new Error('Invalid HTTPS connection address');
  if (typeof value?.token !== 'string' || !/^bt_[0-9a-f]{64}$/.test(value.token)) throw new Error('Invalid remote access Token');
  clipboard.writeText(`BOTSTEAM-CONNECT-1\n${url.origin}\n${value.token}`);
  return { ok: true };
}
module.exports = { desktopAddresses, copyRemoteAccessToken, copyRemoteConnection };
