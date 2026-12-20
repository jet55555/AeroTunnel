// Run with: node internal/web/client_fleet_sort_test.js
// Verifies the default IP-order priority: zero hash first, high temp second,
// normal last; IP is compared numerically inside each priority group.
const assert = require('assert');
const fs = require('fs');
const path = require('path');
const vm = require('vm');

const src = fs.readFileSync(path.join(__dirname, 'client_fleet.js'), 'utf8');
const context = {
  window: {
    __AERO_FLEET_TEST_HOOKS__: true,
    AeroClient: {
      parseIPv4Num(ip) {
        const parts = String(ip || '').split('.');
        if (parts.length !== 4 || parts.some(p => !/^\d+$/.test(p))) return null;
        return parts.reduce((n, p) => n * 256 + Number(p), 0);
      }
    }
  },
  localStorage: { getItem: () => null },
  setTimeout: () => {},
  console
};
vm.createContext(context);
new vm.Script(src, { filename: 'client_fleet.js' }).runInContext(context);

const cmp = context.window.AeroFleet._testCompareMinersByIP;
assert.strictEqual(typeof cmp, 'function', 'sort comparator test hook should be exposed');

const miners = [
  { ip: '192.168.8.10', hashrate_ghs: 1, hashrate_rt: 1, alerts: [] },
  { ip: '192.168.8.2', hashrate_ghs: 2, hashrate_rt: 2, alerts: [] },
  { ip: '192.168.8.5', hashrate_ghs: 1, hashrate_rt: 1, alerts: ['high_temp'] },
  { ip: '192.168.8.3', hashrate_ghs: 0, hashrate_rt: 0, alerts: [] },
  { ip: '192.168.8.1', hashrate_ghs: 0, hashrate_rt: 0, alerts: ['offline'], status: 'offline' },
  { ip: '192.168.8.4', hashrate_ghs: 0, hashrate_rt: 0, alerts: ['zero_hash', 'high_temp'] },
  { ip: '192.168.8.6', hashrate_ghs: 3, hashrate_rt: 3, alerts: ['high_temp'] },
  { ip: '192.168.8.7', hashrate_ghs: 1, hashrate_rt: 0.5, alerts: ['chain_fault'] }
];

const asc = miners.slice().sort((a, b) => cmp(a, b, 'asc')).map(m => m.ip);
assert.deepStrictEqual(asc, [
  '192.168.8.1', '192.168.8.3', '192.168.8.4', // zero/offline (offline also has zero hashrate)
  '192.168.8.5', '192.168.8.6',                // high temperature, IP ascending
  '192.168.8.2', '192.168.8.7', '192.168.8.10' // normal (other alerts included), numeric IP ascending
]);

const desc = miners.slice().sort((a, b) => cmp(a, b, 'desc')).map(m => m.ip);
assert.deepStrictEqual(desc, [
  '192.168.8.4', '192.168.8.3', '192.168.8.1',
  '192.168.8.6', '192.168.8.5',
  '192.168.8.10', '192.168.8.7', '192.168.8.2'
]);

console.log('client_fleet_sort_test: OK (zero hash -> high temp -> normal, numeric IP inside groups)');
