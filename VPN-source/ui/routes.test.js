// 分流計算的測試：node --test
const fs = require('fs'), path = require('path'), test = require('node:test'), assert = require('assert');
const html = fs.readFileSync(path.join(__dirname, 'index.html'), 'utf8');
const src = html.match(/<script id="routes">([\s\S]*?)<\/script>/)[1];
const {parseNet, fmtNet, covers, buildRoutes, filterDns} = new Function(src + ';return {parseNet, fmtNet, covers, buildRoutes, filterDns};')();
const profile = {address4: '10.77.0.2', address6: 'fd12:3456:789a::2', dns: ['1.1.1.1']};
const inVpn = (r, ip) => r.routes.some(x => covers(parseNet(x), parseNet(ip)));

test('格式', () => {
  assert.equal(fmtNet(parseNet('203.0.113.7/24')), '203.0.113.0/24');
  assert.equal(fmtNet(parseNet('2001:db8::1')), '2001:db8:0:0:0:0:0:1/128');
  for (const bad of ['', 'a', '1.2.3', '1.2.3.256', '1.2.3.4/33', '1.2.3.4/', '01.2.3.4', '::1::', '1:2:3', '1:2:3:4:5:6:7:8:9', 'example.com', '1.2.3.4/8/8']) assert.equal(parseNet(bad), null, bad);
});
test('全部走 VPN', () => assert.deepEqual(buildRoutes(profile, false, []).routes, ['0.0.0.0/0', '0:0:0:0:0:0:0:0/0']));
test('區域網路不走 VPN', () => {
  const r = buildRoutes(profile, true, []);
  for (const ip of ['192.168.1.1', '10.1.2.3', '172.16.0.1', '172.31.255.255', '224.0.0.251', '255.255.255.255', 'fe80::1', 'fd00::1']) assert(!inVpn(r, ip), ip);
  for (const ip of ['8.8.8.8', '172.32.0.1', '11.0.0.1', '192.167.255.255', '2606:4700::1', '10.77.0.1', '1.1.1.1', 'fd12:3456:789a::1']) assert(inVpn(r, ip), ip);
});
test('指定 IP 不走 VPN，DNS 一定走', () => {
  const r = buildRoutes(profile, false, ['203.0.113.0/24', '1.0.0.0/8', '198.51.100.7']);
  for (const ip of ['203.0.113.99', '1.2.3.4', '198.51.100.7']) assert(!inVpn(r, ip), ip);
  for (const ip of ['1.1.1.1', '198.51.100.8', '203.0.114.1']) assert(inVpn(r, ip), ip);
});
test('阻擋內容的 DNS 一定走 VPN', () => {
  for (const f of [undefined, 'off', 'x']) assert.deepEqual(filterDns(f), []);
  for (const f of ['ads', 'malware']) {
    const dns = filterDns(f), r = buildRoutes(profile, false, ['94.140.0.0/16', '1.0.0.0/8'], dns);
    assert.equal(dns.length, 2);
    for (const ip of dns) assert(inVpn(r, ip), ip);
    assert(!inVpn(r, '1.1.1.1'));
  }
});
